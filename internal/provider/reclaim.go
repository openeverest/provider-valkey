package provider

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	valkeyv1alpha1 "github.com/valkey-io/valkey-operator/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/openeverest/provider-valkey/definition/components"
	"github.com/openeverest/provider-valkey/internal/common"
)

const (
	// valkeyClusterLabel is the valkey-operator label naming the ValkeyCluster
	// of a ValkeyNode and its PVC.
	valkeyClusterLabel = "valkey.io/cluster"

	// volumeCleanupFinalizer is the valkey-operator finalizer through which a
	// ValkeyNode deletes its PVC. A node deleted without it keeps the PVC.
	volumeCleanupFinalizer = "valkey.io/persistent-volume-cleanup"

	reclaimRecheck = 3 * time.Second
)

// storageReclaimPolicy returns the engine's storageReclaimPolicy parameter,
// Delete when unset. A value it cannot read keeps the data.
func storageReclaimPolicy(in *corev1alpha1.Instance) valkeyv1alpha1.PersistenceReclaimPolicy {
	var cfg components.ValkeyEngineConfig
	if params := in.Spec.Components[common.ComponentEngine].Parameters; params != nil {
		if err := json.Unmarshal(params.Raw, &cfg); err != nil {
			return valkeyv1alpha1.PersistenceReclaimPolicyRetain
		}
	}
	if cfg.StorageReclaimPolicy == "" ||
		strings.EqualFold(cfg.StorageReclaimPolicy, string(valkeyv1alpha1.PersistenceReclaimPolicyDelete)) {
		return valkeyv1alpha1.PersistenceReclaimPolicyDelete
	}
	return valkeyv1alpha1.PersistenceReclaimPolicyRetain
}

// syncReclaimPolicy writes the Instance's reclaim policy to the ValkeyCluster
// and its ValkeyNodes before they are deleted. The operator copies it to the
// nodes one at a time and only while they are healthy, which a deletion cannot
// wait for. With Delete it returns a WaitError until every node has the
// finalizer that deletes its PVC.
func syncReclaimPolicy(c *controller.Context) error {
	policy := storageReclaimPolicy(c.Instance())

	// The cluster first, or the operator would revert the nodes.
	vc := &valkeyv1alpha1.ValkeyCluster{}
	found, err := getOptional(c, vc, c.Name())
	if err != nil {
		return err
	}
	if found && vc.Spec.Persistence != nil && vc.Spec.Persistence.ReclaimPolicy != policy {
		if err := patchReclaimPolicy(c, vc, policy); err != nil {
			return err
		}
	}

	nodes, err := clusterNodes(c)
	if err != nil {
		return err
	}
	pending := 0
	for i := range nodes {
		node := &nodes[i]
		if node.Spec.Persistence == nil {
			continue
		}
		if node.Spec.Persistence.ReclaimPolicy != policy {
			if err := patchReclaimPolicy(c, node, policy); err != nil {
				return err
			}
		}
		// A node already being deleted can get no finalizer anymore.
		if policy == valkeyv1alpha1.PersistenceReclaimPolicyDelete && node.DeletionTimestamp.IsZero() &&
			!slices.Contains(node.Finalizers, volumeCleanupFinalizer) {
			pending++
		}
	}
	if pending > 0 {
		return controller.WaitForDuration(
			fmt.Sprintf("waiting for the valkey-operator to prepare the deletion of %d data volume(s)", pending),
			reclaimRecheck)
	}
	return nil
}

// waitForVolumeDeletion returns a WaitError while ValkeyNodes remain under
// the Delete policy: each one goes only after its PVC is gone, and an
// Instance recreated earlier would find the old volumes.
func waitForVolumeDeletion(c *controller.Context) error {
	if storageReclaimPolicy(c.Instance()) != valkeyv1alpha1.PersistenceReclaimPolicyDelete {
		return nil
	}
	nodes, err := clusterNodes(c)
	if err != nil {
		return err
	}
	remaining := 0
	for i := range nodes {
		if nodes[i].Spec.Persistence != nil {
			remaining++
		}
	}
	if remaining > 0 {
		return controller.WaitForDuration(
			fmt.Sprintf("waiting for %d data volume(s) to be deleted", remaining), reclaimRecheck)
	}
	return nil
}

func clusterNodes(c *controller.Context) ([]valkeyv1alpha1.ValkeyNode, error) {
	nodes := &valkeyv1alpha1.ValkeyNodeList{}
	if err := c.List(nodes, client.MatchingLabels{valkeyClusterLabel: c.Name()}); err != nil {
		return nil, fmt.Errorf("list ValkeyNodes: %w", err)
	}
	return nodes.Items, nil
}

func patchReclaimPolicy(c *controller.Context, obj client.Object, policy valkeyv1alpha1.PersistenceReclaimPolicy) error {
	patch := fmt.Sprintf(`{"spec":{"persistence":{"reclaimPolicy":%q}}}`, policy)
	err := c.Client().Patch(c.Context(), obj, client.RawPatch("application/merge-patch+json", []byte(patch)))
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("set the reclaim policy on %T %s: %w", obj, obj.GetName(), err)
	}
	return nil
}
