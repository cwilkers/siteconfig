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

// Options configures a single render run. The CLI populates it from flags.
type Options struct {
	// OutputDir switches from a single stdout stream to one file per rendered
	// object plus kustomization.yaml.
	OutputDir string

	// Strict turns unresolved template references and a missing ClusterImageSet
	// into errors instead of warnings.
	Strict bool

	// Force allows writing into a non-empty output directory.
	Force bool

	// Verbose raises the logger to debug level.
	Verbose bool
}
