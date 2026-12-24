// Copyright (C) 2026 The OpenEverest Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package provider

import (
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	"github.com/openeverest/openeverest/v2/contract"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	valkeyv1alpha1 "github.com/valkey-io/valkey-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/provider-valkey/internal/common"
)

// clusterPodLabel is set by the valkey-operator on every pod of a cluster.
// Each pod is its own single-replica workload, so this is the only label that
// selects them all.
const clusterPodLabel = "valkey.io/cluster"

// defaultSchedulingPolicy is the engine's scheduling policy when the Instance
// does not set one: the members of each shard prefer separate nodes, as
// valkey-operator recommends for availability, and still schedule on a
// single node. The term selects the provider's pods, narrowed by
// matchLabelKeys to those of the same cluster and shard as the pod being
// scheduled, so the same value applies to every Instance. It is the
// provider's documented placement, not a value written into the Instance.
func defaultSchedulingPolicy() *commonv1alpha1.SchedulingPolicy {
	return &commonv1alpha1.SchedulingPolicy{
		Affinity: &corev1.Affinity{
			PodAntiAffinity: &corev1.PodAntiAffinity{
				PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{
					Weight: 100,
					PodAffinityTerm: corev1.PodAffinityTerm{
						LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{
							contract.ProviderLabel: common.ProviderName,
						}},
						MatchLabelKeys: []string{clusterLabel, shardLabel},
						TopologyKey:    corev1.LabelHostname,
					},
				}},
			},
		},
	}
}

// buildScheduling places the pods of the named cluster from the engine's
// scheduling policy, or defaultSchedulingPolicy when it sets none. A policy
// that is set replaces the provider's placement as a whole, so
// schedulingPolicy: {} sets no constraints.
func buildScheduling(clusterName string, policy *commonv1alpha1.SchedulingPolicy) *valkeyv1alpha1.SchedulingSpec {
	if policy == nil {
		policy = defaultSchedulingPolicy()
	}
	return &valkeyv1alpha1.SchedulingSpec{
		Affinity:     policy.Affinity,
		NodeSelector: policy.NodeSelector,
		Tolerations:  policy.Tolerations,
		TopologySpreadConstraints: controller.TopologySpreadConstraints(policy, map[string]string{
			clusterPodLabel: clusterName,
		}),
	}
}
