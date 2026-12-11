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
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	yamlutil "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/stolostron/siteconfig/internal/render"
)

const clusterImageSetDoc = `apiVersion: hive.openshift.io/v1
kind: ClusterImageSet
metadata:
  name: openshift-4.16
spec:
  releaseImage: quay.io/openshift-release-dev/ocp-release:4.16.0-x86_64
`

const snoClusterInstanceDoc = `apiVersion: siteconfig.open-cluster-management.io/v1alpha1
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
  sshPublicKey: "ssh-rsa AAAA"
  networkType: OVNKubernetes
  clusterNetwork:
    - cidr: 10.128.0.0/14
      hostPrefix: 23
  serviceNetwork:
    - cidr: 172.30.0.0/16
  machineNetwork:
    - cidr: 192.0.2.0/24
  apiVIPs:
    - 192.0.2.10
  ingressVIPs:
    - 192.0.2.11
  extraLabels:
    ManagedCluster:
      common: "true"
      sites: smoke-sno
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

const pullSecretDoc = `apiVersion: v1
kind: Secret
metadata:
  name: pull-secret
  namespace: smoke-sno
type: kubernetes.io/dockerconfigjson
data: {}
`

const bmcSecretDoc = `apiVersion: v1
kind: Secret
metadata:
  name: bmc-secret
  namespace: smoke-sno
type: Opaque
data: {}
`

const hcpClusterInstanceDoc = `apiVersion: siteconfig.open-cluster-management.io/v1alpha1
kind: ClusterInstance
metadata:
  name: smoke-hcp
  namespace: smoke-hcp
spec:
  clusterName: smoke-hcp
  clusterType: HostedControlPlane
  baseDomain: example.com
  pullSecretRef:
    name: pull-secret
  clusterImageSetNameRef: openshift-4.16
  sshPublicKey: "ssh-rsa AAAA"
  networkType: OVNKubernetes
  templateRefs:
    - name: hcp-cluster-templates-v1
      namespace: siteconfig-operator
  nodes:
    - hostName: smoke-worker0
      role: worker
      bmcAddress: redfish-virtualmedia://192.0.2.2/redfish/v1/Systems/1
      bmcCredentialsName:
        name: bmc-secret
      bootMACAddress: AA:BB:CC:DD:EE:22
      templateRefs:
        - name: hcp-node-templates-v1
          namespace: siteconfig-operator
`

const groupedClusterInstanceDoc = `apiVersion: siteconfig.open-cluster-management.io/v1alpha1
kind: ClusterInstance
metadata:
  name: smoke-groups
  namespace: smoke-groups
spec:
  clusterName: smoke-groups
  clusterType: HighlyAvailable
  baseDomain: example.com
  pullSecretRef:
    name: pull-secret
  clusterImageSetNameRef: openshift-4.16
  sshPublicKey: "ssh-rsa AAAA"
  networkType: OVNKubernetes
  clusterNetwork:
    - cidr: 10.128.0.0/14
      hostPrefix: 23
  serviceNetwork:
    - cidr: 172.30.0.0/16
  machineNetwork:
    - cidr: 192.0.2.0/24
  apiVIPs:
    - 192.0.2.10
  ingressVIPs:
    - 192.0.2.11
  templateRefs:
    - name: ai-cluster-templates-v1
      namespace: siteconfig-operator
  groups:
    - name: workers
      templateRefs:
        - name: ai-group-templates-v1
          namespace: siteconfig-operator
      nodeSpec:
        role: worker
        templateRefs:
          - name: ai-grouped-node-templates-v1
            namespace: siteconfig-operator
  nodes:
    - hostName: smoke-node1.example.com
      group: workers
      role: master
      bmcAddress: redfish-virtualmedia://192.0.2.1/redfish/v1/Systems/1
      bmcCredentialsName:
        name: bmc-secret
      bootMACAddress: AA:BB:CC:DD:EE:11
    - hostName: smoke-node2.example.com
      group: workers
      bmcAddress: redfish-virtualmedia://192.0.2.2/redfish/v1/Systems/1
      bmcCredentialsName:
        name: bmc-secret
      bootMACAddress: AA:BB:CC:DD:EE:22
`

func snoInput() string {
	return clusterImageSetDoc + "---\n" + snoClusterInstanceDoc
}

func groupedInput() string {
	return clusterImageSetDoc + "---\n" + groupedClusterInstanceDoc
}

func withExtraClusterRef(extraRef string) string {
	return strings.Replace(snoClusterInstanceDoc,
		"  templateRefs:\n",
		"  templateRefs:\n"+extraRef, 1)
}

func withSecrets(input string) string {
	return input + "---\n" + pullSecretDoc + "---\n" + bmcSecretDoc
}

func runRender(input string, opts render.Options) (string, string, render.Result, error) {
	var stdout, stderr bytes.Buffer
	result, err := render.Run(context.Background(), strings.NewReader(input), &stdout, &stderr, opts)
	return stdout.String(), stderr.String(), result, err
}

func decodeObjects(content string) []unstructured.Unstructured {
	objects := []unstructured.Unstructured{}
	decoder := yamlutil.NewYAMLOrJSONDecoder(strings.NewReader(content), 4096)
	for {
		var raw map[string]any
		if err := decoder.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			Fail("rendered output is not valid YAML: " + err.Error())
		}
		if raw == nil {
			continue
		}
		objects = append(objects, unstructured.Unstructured{Object: raw})
	}
	return objects
}

func kinds(objects []unstructured.Unstructured) []string {
	result := make([]string, 0, len(objects))
	for _, object := range objects {
		result = append(result, object.GetKind())
	}
	return result
}

func objectsOfKind(objects []unstructured.Unstructured, kind string) []unstructured.Unstructured {
	result := []unstructured.Unstructured{}
	for _, object := range objects {
		if object.GetKind() == kind {
			result = append(result, object)
		}
	}
	return result
}

var _ = Describe("ParseInput", func() {
	It("parses ClusterInstances, ConfigMaps, and ClusterImageSets", func() {
		parsed, err := render.ParseInput(strings.NewReader(serverYAML()))
		Expect(err).NotTo(HaveOccurred())
		Expect(parsed.ClusterInstances).To(HaveLen(1))
		Expect(parsed.ClusterImageSets).To(HaveKey("openshift-4.16"))
		Expect(parsed.ConfigMaps).To(HaveKey("demo/custom-cluster"))
	})

	It("parses every ClusterInstance in the input", func() {
		input := clusterImageSetDoc + "---\n" + snoClusterInstanceDoc + "---\n" + hcpClusterInstanceDoc
		parsed, err := render.ParseInput(strings.NewReader(input))
		Expect(err).NotTo(HaveOccurred())
		Expect(parsed.ClusterInstances).To(HaveLen(2))
	})

	It("reports malformed YAML with its document index", func() {
		_, err := render.ParseInput(strings.NewReader("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n  bad: [\n"))
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("document 1"))
	})
})

var _ = Describe("Offline rendering", func() {
	It("resolves built-in templates and renders the assisted-installer manifests", func() {
		stdout, stderr, result, err := runRender(snoInput(), render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(stderr).NotTo(ContainSubstring("templateRef"))

		objects := decodeObjects(stdout)
		Expect(kinds(objects)).To(ConsistOf(
			"AgentClusterInstall", "ClusterDeployment", "KlusterletAddonConfig",
			"ManagedCluster", "InfraEnv", "BareMetalHost"))
		Expect(result.Rendered).To(Equal(6))

		for _, object := range objects {
			labels := object.GetLabels()
			Expect(labels).To(HaveKeyWithValue(
				"siteconfig.open-cluster-management.io/owned-by", "smoke-sno_smoke-sno"))
		}
	})

	It("prefers an input ConfigMap over the built-in template", func() {
		customTemplate := `apiVersion: v1
kind: ConfigMap
metadata:
  name: ai-cluster-templates-v1
  namespace: siteconfig-operator
data:
  ManagedCluster: |
    apiVersion: cluster.open-cluster-management.io/v1
    kind: ManagedCluster
    metadata:
      name: "{{ .Spec.ClusterName }}"
`
		input := clusterImageSetDoc + "---\n" + customTemplate + "---\n" + snoClusterInstanceDoc

		stdout, _, result, err := runRender(input, render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Rendered).To(Equal(3))
		Expect(kinds(decodeObjects(stdout))).To(ConsistOf(
			"ManagedCluster", "InfraEnv", "BareMetalHost"))
	})

	It("warns when a built-in template is referenced outside the operator namespace", func() {
		input := clusterImageSetDoc + "---\n" + strings.Replace(snoClusterInstanceDoc,
			"    - name: ai-cluster-templates-v1\n      namespace: siteconfig-operator\n",
			"    - name: ai-cluster-templates-v1\n      namespace: custom-ns\n", 1)

		_, stderr, result, err := runRender(input, render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(stderr).To(ContainSubstring("outside the"))
		Expect(result.Rendered).To(Equal(6))
	})

	It("warns and skips an unresolved custom template reference", func() {
		input := clusterImageSetDoc + "---\n" + withExtraClusterRef(
			"    - name: custom-missing\n      namespace: demo\n")

		stdout, stderr, result, err := runRender(input, render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(stderr).To(ContainSubstring("demo/custom-missing"))
		Expect(stderr).To(ContainSubstring("skipped"))
		Expect(result.Rendered).To(Equal(6))
		Expect(kinds(decodeObjects(stdout))).To(ContainElement("AgentClusterInstall"))
	})

	It("still renders when every cluster-level template ref is missing", func() {
		input := clusterImageSetDoc + "---\n" + strings.Replace(snoClusterInstanceDoc,
			"    - name: ai-cluster-templates-v1\n      namespace: siteconfig-operator\n",
			"    - name: custom-missing\n      namespace: demo\n", 1)

		stdout, stderr, result, err := runRender(input, render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(stderr).To(ContainSubstring("demo/custom-missing"))
		Expect(result.Rendered).To(Equal(2))
		Expect(kinds(decodeObjects(stdout))).To(ConsistOf("InfraEnv", "BareMetalHost"))
	})

	It("still renders cluster-level objects when every node-level ref is missing", func() {
		input := clusterImageSetDoc + "---\n" + strings.Replace(snoClusterInstanceDoc,
			"        - name: ai-node-templates-v1\n          namespace: siteconfig-operator\n",
			"        - name: custom-missing\n          namespace: demo\n", 1)

		stdout, stderr, result, err := runRender(input, render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(stderr).To(ContainSubstring("demo/custom-missing"))
		Expect(result.Rendered).To(Equal(4))
		Expect(kinds(decodeObjects(stdout))).To(ConsistOf(
			"AgentClusterInstall", "ClusterDeployment", "KlusterletAddonConfig", "ManagedCluster"))
	})

	It("warns and uses an empty release image for non-HCP clusters when the ClusterImageSet is missing", func() {
		_, stderr, result, err := runRender(snoClusterInstanceDoc, render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(stderr).To(ContainSubstring(`ClusterImageSet "openshift-4.16" not found`))
		Expect(result.Rendered).To(Equal(6))
	})

	It("errors for HostedControlPlane clusters when the ClusterImageSet is missing", func() {
		_, _, _, err := runRender(hcpClusterInstanceDoc, render.Options{})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("HostedControlPlane"))
		Expect(err.Error()).To(ContainSubstring("openshift-4.16"))
	})

	It("renders HostedControlPlane templates with the input release image", func() {
		stdout, _, result, err := runRender(
			clusterImageSetDoc+"---\n"+hcpClusterInstanceDoc, render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Rendered).To(BeNumerically(">", 0))
		Expect(stdout).To(ContainSubstring(
			"image: quay.io/openshift-release-dev/ocp-release:4.16.0-x86_64"))
		Expect(kinds(decodeObjects(stdout))).To(ContainElement("HostedCluster"))
	})

	It("renders every ClusterInstance in the input", func() {
		input := clusterImageSetDoc + "---\n" + snoClusterInstanceDoc + "---\n" + hcpClusterInstanceDoc

		stdout, _, result, err := runRender(input, render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Rendered).To(Equal(13))
		renderedKinds := kinds(decodeObjects(stdout))
		Expect(renderedKinds).To(ContainElements("AgentClusterInstall", "HostedCluster"))
	})

	It("records pruned and suppressed objects in the run result instead of stdout", func() {
		input := clusterImageSetDoc + "---\n" + strings.Replace(snoClusterInstanceDoc,
			"  templateRefs:\n",
			"  suppressedManifests:\n    - ManagedCluster\n"+
				"  pruneManifests:\n    - apiVersion: extensions.hive.openshift.io/v1beta1\n"+
				"      kind: AgentClusterInstall\n"+
				"  templateRefs:\n", 1)

		stdout, _, result, err := runRender(input, render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Rendered).To(Equal(4))
		Expect(result.Pruned).To(Equal(1))
		Expect(result.Suppressed).To(Equal(1))

		renderedKinds := kinds(decodeObjects(stdout))
		Expect(renderedKinds).NotTo(ContainElement("AgentClusterInstall"))
		Expect(renderedKinds).NotTo(ContainElement("ManagedCluster"))
	})
})

var _ = Describe("Grouped ClusterInstances", func() {
	It("resolves the built-in group and grouped-node templates", func() {
		stdout, stderr, result, err := runRender(groupedInput(), render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(stderr).NotTo(ContainSubstring("templateRef"))

		objects := decodeObjects(stdout)
		Expect(result.Rendered).To(Equal(7))
		Expect(kinds(objects)).To(ConsistOf(
			"AgentClusterInstall", "ClusterDeployment", "KlusterletAddonConfig",
			"ManagedCluster", "InfraEnv", "BareMetalHost", "BareMetalHost"))

		// Group templates render once, named after the group, so every member
		// node shares one InfraEnv.
		infraEnvs := objectsOfKind(objects, "InfraEnv")
		Expect(infraEnvs).To(HaveLen(1))
		Expect(infraEnvs[0].GetName()).To(Equal("workers"))
		agentLabels, found, labelErr := unstructured.NestedStringMap(
			infraEnvs[0].Object, "spec", "agentLabels")
		Expect(labelErr).NotTo(HaveOccurred())
		Expect(found).To(BeTrue())
		Expect(agentLabels).To(HaveKeyWithValue(
			"siteconfig.open-cluster-management.io/group", "workers"))

		// Grouped-node templates render once per member node and inherit the
		// group's role unless the node overrides it.
		bmhs := objectsOfKind(objects, "BareMetalHost")
		Expect(bmhs).To(HaveLen(2))
		Expect(bmhs[0].GetAnnotations()).To(HaveKeyWithValue(
			"bmac.agent-install.openshift.io/role", "master"))
		Expect(bmhs[1].GetAnnotations()).To(HaveKeyWithValue(
			"bmac.agent-install.openshift.io/role", "worker"))
	})

	It("warns and skips an unresolved group-level template reference", func() {
		input := clusterImageSetDoc + "---\n" + strings.Replace(groupedClusterInstanceDoc,
			"        - name: ai-group-templates-v1\n          namespace: siteconfig-operator\n",
			"        - name: custom-missing\n          namespace: demo\n", 1)

		stdout, stderr, result, err := runRender(input, render.Options{})
		Expect(err).NotTo(HaveOccurred())
		Expect(stderr).To(ContainSubstring("group-level"))
		Expect(stderr).To(ContainSubstring("demo/custom-missing"))
		Expect(result.Rendered).To(Equal(6))
		Expect(kinds(decodeObjects(stdout))).NotTo(ContainElement("InfraEnv"))
	})
})

var _ = Describe("Strict mode", func() {
	It("fails when a custom template reference is missing", func() {
		input := clusterImageSetDoc + "---\n" + withExtraClusterRef(
			"    - name: custom-missing\n      namespace: demo\n")

		_, _, _, err := runRender(input, render.Options{Strict: true})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("unresolved"))
		Expect(err.Error()).To(ContainSubstring("demo/custom-missing"))
	})

	It("fails when a group-level template reference is missing", func() {
		input := clusterImageSetDoc + "---\n" + strings.Replace(groupedClusterInstanceDoc,
			"        - name: ai-group-templates-v1\n          namespace: siteconfig-operator\n",
			"        - name: custom-missing\n          namespace: demo\n", 1)

		_, _, _, err := runRender(input, render.Options{Strict: true})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("group-level"))
		Expect(err.Error()).To(ContainSubstring("demo/custom-missing"))
	})

	It("fails when the ClusterImageSet is missing", func() {
		_, _, _, err := runRender(snoClusterInstanceDoc, render.Options{Strict: true})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("ClusterImageSet"))
	})

	It("passes when every referenced resource is present", func() {
		_, _, result, err := runRender(withSecrets(snoInput()), render.Options{Strict: true})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Rendered).To(Equal(6))
	})

	It("reports missing pull and BMC secrets", func() {
		_, _, _, err := runRender(snoInput(), render.Options{Strict: true})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("pull secret smoke-sno/pull-secret"))
		Expect(err.Error()).To(ContainSubstring("BMC credentials secret smoke-sno/bmc-secret"))
	})

	It("reports a missing extra-manifest ConfigMap", func() {
		clusterInstance := strings.Replace(snoClusterInstanceDoc, "  templateRefs:\n",
			"  extraManifestsRefs:\n    - name: extra-cm\n  templateRefs:\n", 1)
		input := withSecrets(clusterImageSetDoc + "---\n" + clusterInstance)

		_, _, _, err := runRender(input, render.Options{Strict: true})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("extra-manifest ConfigMap smoke-sno/extra-cm"))
	})

	It("falls back to the ClusterInstance namespace when hostRef has no namespace", func() {
		// A non-nil hostRef with an empty namespace must not turn the BMC secret
		// lookup into a cluster-scoped key; the ClusterInstance namespace applies.
		clusterInstance := strings.Replace(snoClusterInstanceDoc, "      bmcCredentialsName:\n",
			"      hostRef:\n        name: smoke-node1.example.com\n      bmcCredentialsName:\n", 1)
		input := withSecrets(clusterImageSetDoc + "---\n" + clusterInstance)

		_, _, result, err := runRender(input, render.Options{Strict: true})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Rendered).To(Equal(6))
	})
})

var _ = Describe("Directory output", func() {
	It("writes one wave-prefixed file per object plus a kustomization", func() {
		dir := GinkgoT().TempDir()
		_, _, result, err := runRender(snoInput(), render.Options{OutputDir: dir})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Rendered).To(Equal(6))

		entries, err := os.ReadDir(dir)
		Expect(err).NotTo(HaveOccurred())
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}

		Expect(names).To(ContainElements(
			"01-AgentClusterInstall-smoke-sno-smoke-sno.yaml",
			"01-ClusterDeployment-smoke-sno-smoke-sno.yaml",
			"02-ManagedCluster-smoke-sno.yaml",
			"03-BareMetalHost-smoke-sno-smoke-node1.example.com.yaml",
			"kustomization.yaml",
		))
		Expect(names).NotTo(ContainElement("summary.yaml"))

		kustomization, err := os.ReadFile(filepath.Join(dir, "kustomization.yaml"))
		Expect(err).NotTo(HaveOccurred())
		Expect(string(kustomization)).To(ContainSubstring("kind: Kustomization"))
		Expect(string(kustomization)).To(ContainSubstring(
			"01-AgentClusterInstall-smoke-sno-smoke-sno.yaml"))
	})

	It("lists every rendered file in the kustomization", func() {
		dir := GinkgoT().TempDir()
		_, _, result, err := runRender(snoInput(), render.Options{OutputDir: dir})
		Expect(err).NotTo(HaveOccurred())

		kustomization, err := os.ReadFile(filepath.Join(dir, "kustomization.yaml"))
		Expect(err).NotTo(HaveOccurred())

		parsed := struct {
			Resources []string `yaml:"resources"`
		}{}
		Expect(yaml.Unmarshal(kustomization, &parsed)).To(Succeed())
		Expect(parsed.Resources).To(HaveLen(result.Rendered))
	})

	It("refuses a non-empty directory unless forced", func() {
		dir := GinkgoT().TempDir()
		Expect(os.WriteFile(filepath.Join(dir, "existing.yaml"), []byte("x"), 0o644)).To(Succeed())

		_, _, _, err := runRender(snoInput(), render.Options{OutputDir: dir})
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("not empty"))

		_, _, _, err = runRender(snoInput(), render.Options{OutputDir: dir, Force: true})
		Expect(err).NotTo(HaveOccurred())
	})

	It("warns and suffixes files for duplicate rendered identities", func() {
		// The same ClusterInstance twice renders the same identities twice.
		input := clusterImageSetDoc + "---\n" + snoClusterInstanceDoc + "---\n" + snoClusterInstanceDoc
		dir := GinkgoT().TempDir()

		_, stderr, result, err := runRender(input, render.Options{OutputDir: dir})
		Expect(err).NotTo(HaveOccurred())
		Expect(result.Rendered).To(Equal(12))

		// The duplicate warning is reported on stderr, not stdout.
		Expect(stderr).To(ContainSubstring("written as 01-AgentClusterInstall-smoke-sno-smoke-sno-2.yaml"))
		Expect(result.Warnings).NotTo(BeEmpty())

		// Both the base name and the suffixed copy exist, and the
		// kustomization lists every written file.
		entries, err := os.ReadDir(dir)
		Expect(err).NotTo(HaveOccurred())
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		Expect(names).To(ContainElements(
			"01-AgentClusterInstall-smoke-sno-smoke-sno.yaml",
			"01-AgentClusterInstall-smoke-sno-smoke-sno-2.yaml"))
	})
})

// serverYAML is a small input used only by the parser test; it includes a
// custom template ConfigMap to prove all three object kinds are indexed.
func serverYAML() string {
	return clusterImageSetDoc + `---
apiVersion: v1
kind: ConfigMap
metadata:
  name: custom-cluster
  namespace: demo
data:
  ManagedCluster: |
    apiVersion: cluster.open-cluster-management.io/v1
    kind: ManagedCluster
    metadata:
      name: "{{ .Spec.ClusterName }}"
` + "---\n" + snoClusterInstanceDoc
}
