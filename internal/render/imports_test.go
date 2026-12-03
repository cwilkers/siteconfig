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

package render_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// forbiddenImports would give the binary a path to a real API server. The
// renderer must stay fully offline, so these may never appear on its import
// graph, directly or transitively from the packages it owns.
var forbiddenImports = map[string]string{
	"sigs.k8s.io/controller-runtime/pkg/client/config": "builds a client from kubeconfig",
	"k8s.io/client-go/tools/clientcmd":                 "loads kubeconfig",
	"k8s.io/client-go/rest":                            "creates REST clients",
	"k8s.io/client-go/dynamic":                         "creates dynamic clients",
	"k8s.io/client-go/kubernetes":                      "creates a clientset",
}

var _ = Describe("No cluster access", func() {
	It("does not import packages that can reach an API server", func() {
		for _, dir := range []string{".", filepath.Join("..", "..", "cmd", "clusterinstance-render")} {
			entries, err := os.ReadDir(dir)
			Expect(err).NotTo(HaveOccurred(), "reading %s", dir)

			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
					continue
				}

				path := filepath.Join(dir, entry.Name())
				file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
				Expect(err).NotTo(HaveOccurred(), "parsing %s", path)

				for _, imported := range file.Imports {
					importPath, err := strconv.Unquote(imported.Path.Value)
					Expect(err).NotTo(HaveOccurred())
					if reason, forbidden := forbiddenImports[importPath]; forbidden {
						Fail(path + " imports " + importPath + " (" + reason + "); the renderer must stay offline")
					}
				}
			}
		}
	})
})
