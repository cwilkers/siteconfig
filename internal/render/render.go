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

	"go.uber.org/zap"

	"github.com/stolostron/siteconfig/api/v1alpha1"
	clusterinstance "github.com/stolostron/siteconfig/internal/controller/clusterinstance"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Validate checks the ClusterInstance's structural (API-level) rules. It does
// not check for the existence of cluster resources such as Secrets or
// ClusterImageSets; callers validate before lenient reference filtering so an
// otherwise-valid ClusterInstance is not rejected for a missing optional ref.
func Validate(clusterInstance *v1alpha1.ClusterInstance) error {
	if clusterInstance.Spec.ClusterName == "" {
		return fmt.Errorf("clusterInstance validation failed: missing cluster name")
	}
	if clusterInstance.Spec.ClusterImageSetNameRef == "" {
		return fmt.Errorf("clusterInstance validation failed: missing clusterImageSetNameRef")
	}
	if err := v1alpha1.ValidateClusterInstance(clusterInstance); err != nil {
		return fmt.Errorf("clusterInstance validation failed: %w", err)
	}
	return nil
}

// Render runs the operator's template engine against the offline client. No
// live resources are consulted. Callers should run Validate on the original
// ClusterInstance before resolving references.
func Render(
	ctx context.Context,
	offlineClient client.Client,
	clusterInstance *v1alpha1.ClusterInstance,
	logger *zap.Logger,
) (clusterinstance.RenderedObjectCollection, error) {
	if logger == nil {
		logger = zap.NewNop()
	}

	collection, err := clusterinstance.NewTemplateEngine().ProcessTemplates(
		ctx, offlineClient, logger, *clusterInstance)
	if err != nil {
		return clusterinstance.RenderedObjectCollection{},
			fmt.Errorf("failed to render ClusterInstance templates: %w", err)
	}

	return collection, nil
}
