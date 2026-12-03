/*
Copyright 2024.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// clusterinstance-render renders the manifests a SiteConfig ClusterInstance
// would produce, without contacting a Kubernetes cluster.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/spf13/pflag"

	"github.com/stolostron/siteconfig/internal/render"
)

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	flags := pflag.NewFlagSet("clusterinstance-render", pflag.ContinueOnError)
	flags.SetOutput(stderr)

	var opts render.Options
	flags.StringVarP(&opts.OutputDir, "output-dir", "o", "",
		"write one file per rendered object plus kustomization.yaml to this directory")
	flags.BoolVar(&opts.Strict, "strict", false,
		"require every referenced template, ClusterImageSet, secret, and extra-manifest ConfigMap in the input")
	flags.BoolVar(&opts.Force, "force", false,
		"allow writing into a non-empty output directory")
	flags.BoolVarP(&opts.Verbose, "verbose", "v", false, "enable debug logging")
	var help bool
	flags.BoolVarP(&help, "help", "h", false, "show usage")

	flags.Usage = func() {
		_, _ = fmt.Fprintf(stderr, `Usage:
  clusterinstance-render [flags] [FILE | -]

Render the manifests every SiteConfig ClusterInstance in the input would
produce, fully offline.

Input is pre-rendered YAML, typically the output of a separate build step:

  kustomize build path/to/site-config | clusterinstance-render

Built-in ai/ibi/hcp template ConfigMaps are supplied by this binary. Custom
template ConfigMaps, the ClusterImageSet, and any referenced secrets are read
from the input; missing non-built-in resources produce warnings unless --strict
is set. HostedControlPlane clusters require their ClusterImageSet in the input.

Arguments:
  FILE                  pre-rendered YAML file; "-" or omitted reads stdin

Flags:
`)
		flags.PrintDefaults()
	}

	if err := flags.Parse(args); err != nil {
		if errors.Is(err, pflag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if help {
		flags.Usage()
		return exitOK
	}
	if flags.NArg() > 1 {
		_, _ = fmt.Fprintf(stderr, "clusterinstance-render: expected at most one input file, got %d\n", flags.NArg())
		flags.Usage()
		return exitUsage
	}

	input := stdin
	if flags.NArg() == 1 && flags.Arg(0) != "-" {
		if info, statErr := os.Stat(flags.Arg(0)); statErr == nil && info.IsDir() {
			_, _ = fmt.Fprintf(stderr,
				"clusterinstance-render: %s is a directory; run kustomize build and pass the resulting YAML\n",
				flags.Arg(0))
			return exitUsage
		}

		file, err := os.Open(flags.Arg(0)) //nolint:gosec // the input path is the CLI's purpose
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "clusterinstance-render: %v\n", err)
			return exitError
		}
		defer func() {
			_ = file.Close()
		}()
		input = file
	}

	if _, err := render.Run(context.Background(), input, stdout, stderr, opts); err != nil {
		_, _ = fmt.Fprintf(stderr, "clusterinstance-render: %v\n", err)
		return exitError
	}

	return exitOK
}
