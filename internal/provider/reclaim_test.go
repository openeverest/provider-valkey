package provider

import (
	"testing"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	valkeyv1alpha1 "github.com/valkey-io/valkey-operator/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestCleanupReclaimPolicy(t *testing.T) {
	const (
		retain = valkeyv1alpha1.PersistenceReclaimPolicyRetain
		remove = valkeyv1alpha1.PersistenceReclaimPolicyDelete
	)
	persistence := func(policy valkeyv1alpha1.PersistenceReclaimPolicy) *valkeyv1alpha1.PersistenceSpec {
		return &valkeyv1alpha1.PersistenceSpec{Size: resource.MustParse("1Gi"), ReclaimPolicy: policy}
	}
	objects := func(policy valkeyv1alpha1.PersistenceReclaimPolicy, finalizers ...string) []client.Object {
		return []client.Object{
			&valkeyv1alpha1.ValkeyCluster{
				ObjectMeta: metav1.ObjectMeta{Name: testInstance, Namespace: testNamespace},
				Spec:       valkeyv1alpha1.ValkeyClusterSpec{Persistence: persistence(policy)},
			},
			&valkeyv1alpha1.ValkeyNode{
				ObjectMeta: metav1.ObjectMeta{
					Name: testInstance + "-0-0", Namespace: testNamespace,
					Labels:     map[string]string{valkeyClusterLabel: testInstance},
					Finalizers: finalizers,
				},
				Spec: valkeyv1alpha1.ValkeyNodeSpec{Persistence: persistence(policy)},
			},
		}
	}
	instance := func(parameters string) *corev1alpha1.Instance {
		in := newTestInstance("", false)
		if parameters != "" {
			engineParameters(parameters)(in)
		}
		return in
	}
	node := func(t *testing.T, cl client.Client) *valkeyv1alpha1.ValkeyNode {
		t.Helper()
		n := &valkeyv1alpha1.ValkeyNode{}
		require.NoError(t, cl.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: testInstance + "-0-0"}, n))
		return n
	}
	clusterGone := func(t *testing.T, cl client.Client) bool {
		t.Helper()
		err := cl.Get(t.Context(), types.NamespacedName{Namespace: testNamespace, Name: testInstance}, &valkeyv1alpha1.ValkeyCluster{})
		return apierrors.IsNotFound(err)
	}
	p := &Provider{}

	t.Run("Retain overrides a Delete the nodes still hold", func(t *testing.T) {
		c, cl := newTestContext(t, instance(`{"storageReclaimPolicy":"Retain"}`), interceptor.Funcs{},
			objects(remove, volumeCleanupFinalizer)...)
		require.NoError(t, p.Cleanup(c))
		assert.True(t, clusterGone(t, cl))
		assert.Equal(t, retain, node(t, cl).Spec.Persistence.ReclaimPolicy)
	})

	t.Run("unset deletes: waits for the finalizer, then for the nodes", func(t *testing.T) {
		c, cl := newTestContext(t, instance(""), interceptor.Funcs{}, objects(retain)...)

		assert.True(t, controller.IsWaitError(p.Cleanup(c)))
		assert.False(t, clusterGone(t, cl), "cluster deleted before the node could delete its volume")
		n := node(t, cl)
		assert.Equal(t, remove, n.Spec.Persistence.ReclaimPolicy)

		// The operator adds its finalizer.
		n.Finalizers = []string{volumeCleanupFinalizer}
		require.NoError(t, cl.Update(t.Context(), n))
		assert.True(t, controller.IsWaitError(p.Cleanup(c)))
		assert.True(t, clusterGone(t, cl))

		// Garbage collection deletes the node; the operator removes the PVC and the finalizer.
		n = node(t, cl)
		require.NoError(t, cl.Delete(t.Context(), n))
		assert.True(t, controller.IsWaitError(p.Cleanup(c)))
		n = node(t, cl)
		n.Finalizers = nil
		require.NoError(t, cl.Update(t.Context(), n))
		require.NoError(t, p.Cleanup(c))
	})
}
