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

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testInput = `apiVersion: hive.openshift.io/v1
kind: ClusterImageSet
metadata:
  name: openshift-4.16
spec:
  releaseImage: quay.io/openshift-release-dev/ocp-release:4.16.0-x86_64
---
apiVersion: siteconfig.open-cluster-management.io/v1alpha1
kind: ClusterInstance
metadata:
  name: smoke-sno
  namespace: smoke-sno
spec:
  clusterName: smoke-sno
  clusterType: SNO
  baseDomain: example.com
  pullSecretRef:
    name: pull-secret
  clusterImageSetNameRef: openshift-4.16
  templateRefs:
    - name: ai-cluster-templates-v1
      namespace: siteconfig-operator
  nodes:
    - hostName: smoke-node1.example.com
      role: master
      bmcAddress: redfish-virtualmedia://192.0.2.1/redfish/v1/Systems/1
      bmcCredentialsName:
        name: bmc-secret
      bootMACAddress: AA:BB:CC:DD:EE:11
      templateRefs:
        - name: ai-node-templates-v1
          namespace: siteconfig-operator
`

func TestRunFromStdin(t *testing.T) {
	// Prove the tool ignores kubeconfig discovery entirely.
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "missing-kubeconfig"))
	t.Setenv("HOME", t.TempDir())

	var stdout, stderr bytes.Buffer
	exitCode := run(nil, strings.NewReader(testInput), &stdout, &stderr)

	if exitCode != exitOK {
		t.Fatalf("expected exit %d, got %d (stderr: %s)", exitOK, exitCode, stderr.String())
	}
	if !strings.Contains(stdout.String(), "kind: AgentClusterInstall") {
		t.Fatalf("expected rendered AgentClusterInstall, got:\n%s", stdout.String())
	}
}

func TestRunFromInputFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "input.yaml")
	if err := os.WriteFile(path, []byte(testInput), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	exitCode := run([]string{path}, strings.NewReader(""), &stdout, &stderr)

	if exitCode != exitOK {
		t.Fatalf("expected exit %d, got %d (stderr: %s)", exitOK, exitCode, stderr.String())
	}
	if !strings.Contains(stdout.String(), "kind: AgentClusterInstall") {
		t.Fatalf("expected rendered AgentClusterInstall, got:\n%s", stdout.String())
	}
}

func TestRunWritesOutputDirectory(t *testing.T) {
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer

	exitCode := run([]string{"-o", dir}, strings.NewReader(testInput), &stdout, &stderr)
	if exitCode != exitOK {
		t.Fatalf("expected exit %d, got %d (stderr: %s)", exitOK, exitCode, stderr.String())
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	joined := strings.Join(names, ",")
	for _, expected := range []string{"kustomization.yaml", "01-AgentClusterInstall-smoke-sno-smoke-sno.yaml"} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("expected %s in %v", expected, names)
		}
	}
}

func TestRunUsageAndFileErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer

	if code := run([]string{"-h"}, strings.NewReader(""), &stdout, &stderr); code != exitOK {
		t.Fatalf("expected -h to exit %d, got %d", exitOK, code)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"--no-such-flag"}, strings.NewReader(""), &stdout, &stderr); code != exitUsage {
		t.Fatalf("expected unknown flag to exit %d, got %d", exitUsage, code)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"a", "b"}, strings.NewReader(""), &stdout, &stderr); code != exitUsage {
		t.Fatalf("expected extra arguments to exit %d, got %d", exitUsage, code)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{t.TempDir()}, strings.NewReader(""), &stdout, &stderr); code != exitUsage {
		t.Fatalf("expected directory input to exit %d, got %d", exitUsage, code)
	}

	stdout.Reset()
	stderr.Reset()
	missing := filepath.Join(t.TempDir(), "missing.yaml")
	if code := run([]string{missing}, strings.NewReader(""), &stdout, &stderr); code != exitError {
		t.Fatalf("expected missing file to exit %d, got %d", exitError, code)
	}
}
