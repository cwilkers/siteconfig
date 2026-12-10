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

package render

import (
	"context"
	"fmt"
	"io"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	clusterinstance "github.com/stolostron/siteconfig/internal/controller/clusterinstance"
)

// Run parses pre-rendered YAML, renders every ClusterInstance it contains, and
// writes the result to stdout or opts.OutputDir.
func Run(ctx context.Context, input io.Reader, stdout, stderr io.Writer, opts Options) (Result, error) {
	parsed, err := ParseInput(input)
	if err != nil {
		return Result{}, err
	}
	if len(parsed.ClusterInstances) == 0 {
		return Result{}, fmt.Errorf("no ClusterInstance found in input")
	}

	logger := newLogger(stderr, opts.Verbose)
	defer func() {
		_ = logger.Sync()
	}()

	warnings := append([]string{}, parsed.Warnings...)
	collections := make([]clusterinstance.RenderedObjectCollection, 0, len(parsed.ClusterInstances))
	for _, clusterInstance := range parsed.ClusterInstances {
		identity := namespacedKey(clusterInstance.Namespace, clusterInstance.Name)

		if err := Validate(clusterInstance); err != nil {
			return Result{}, fmt.Errorf("clusterInstance %s: %w", identity, err)
		}

		resolved, err := Resolve(parsed, clusterInstance, opts)
		if err != nil {
			return Result{}, fmt.Errorf("clusterInstance %s: %w", identity, err)
		}
		warnings = append(warnings, prefixWarnings(identity, resolved.Warnings)...)

		collection, err := Render(ctx, resolved.Client, resolved.ClusterInstance, logger)
		if err != nil {
			return Result{}, fmt.Errorf("clusterInstance %s: %w", identity, err)
		}
		collections = append(collections, collection)
	}

	for _, warning := range warnings {
		_, _ = fmt.Fprintf(stderr, "warning: %s\n", warning)
	}

	var result Result
	var writeErr error
	if opts.OutputDir != "" {
		result, writeErr = WriteDirectory(opts.OutputDir, collections, opts.Force)
	} else {
		result, writeErr = WriteStdout(stdout, collections)
	}
	if writeErr != nil {
		return result, writeErr
	}
	for _, warning := range result.Warnings {
		_, _ = fmt.Fprintf(stderr, "warning: %s\n", warning)
	}

	if opts.OutputDir != "" {
		_, _ = fmt.Fprintf(stderr,
			"rendered %d object(s) from %d ClusterInstance(s) to %s (%d pruned, %d suppressed)\n",
			result.Rendered, len(collections), opts.OutputDir, result.Pruned, result.Suppressed)
	} else {
		_, _ = fmt.Fprintf(stderr,
			"rendered %d object(s) from %d ClusterInstance(s) (%d pruned, %d suppressed)\n",
			result.Rendered, len(collections), result.Pruned, result.Suppressed)
	}
	return result, nil
}

// prefixWarnings makes per-ClusterInstance warnings distinguishable when the
// input contains more than one cluster.
func prefixWarnings(identity string, warnings []string) []string {
	prefixed := make([]string, 0, len(warnings))
	for _, warning := range warnings {
		prefixed = append(prefixed, fmt.Sprintf("%s: %s", identity, warning))
	}
	return prefixed
}

func newLogger(w io.Writer, verbose bool) *zap.Logger {
	level := zapcore.WarnLevel
	if verbose {
		level = zapcore.DebugLevel
	}

	encoderConfig := zap.NewProductionEncoderConfig()
	encoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
	core := zapcore.NewCore(
		zapcore.NewConsoleEncoder(encoderConfig),
		zapcore.AddSync(w),
		level,
	)
	return zap.New(core)
}
