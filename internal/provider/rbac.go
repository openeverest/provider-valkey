package provider

// Run `make manifests` to regenerate config/rbac/role.yaml from these markers.
// This file contains kubebuilder RBAC markers for controller-gen.
// See: https://book.kubebuilder.io/reference/markers/rbac

// Base RBAC (required by all providers):
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances/finalizers,verbs=update
// +kubebuilder:rbac:groups=core.openeverest.io,resources=providers,verbs=get;list;watch
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch

// Startup gate (provider-runtime holds a new build until the installed
// OpenEverest supports its contract version, then records that version on
// this provider's Provider; keep resourceNames in sync with
// common.ProviderName):
// +kubebuilder:rbac:groups=apiextensions.k8s.io,resources=customresourcedefinitions,resourceNames=providers.core.openeverest.io,verbs=get
// +kubebuilder:rbac:groups=core.openeverest.io,resources=providers/status,resourceNames=valkey,verbs=patch

// =============================================================================
// PROVIDER-SPECIFIC RBAC — permissions for the valkey-operator resources
// this provider creates and reads.
// =============================================================================
// +kubebuilder:rbac:groups=valkey.io,resources=valkeyclusters,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=valkey.io,resources=valkeyclusters/status,verbs=get
// +kubebuilder:rbac:groups=valkey.io,resources=valkeyclusters/finalizers,verbs=update
// patch: Cleanup sets the storage reclaim policy on the nodes.
// +kubebuilder:rbac:groups=valkey.io,resources=valkeynodes,verbs=get;list;watch;patch

// Core resources used to read connection endpoints, pass through config, and
// write the connection secret managed by the provider-runtime.
// +kubebuilder:rbac:groups="",resources=secrets;configmaps;services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=list

// The cert-manager Certificates an issuer of spec.parameters.tls signs.
// +kubebuilder:rbac:groups=cert-manager.io,resources=certificates,verbs=get;list;watch;create;update;patch;delete

// Monitoring contract: the runtime watches the Instances' bindings and the
// destinations and classes they reference, and reads the kube-system
// namespace UID that identifies the cluster in the published sources.
// +kubebuilder:rbac:groups=monitoring.openeverest.io,resources=monitoringclasses;monitoringdestinations;monitoringbindings,verbs=get;list;watch
// +kubebuilder:rbac:groups=monitoring.openeverest.io,resources=monitoringbindings/status,verbs=patch
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get

// The PodMonitors and VMPodScrapes earlier releases created, deleted on upgrade.
// +kubebuilder:rbac:groups=monitoring.coreos.com,resources=podmonitors,verbs=delete
// +kubebuilder:rbac:groups=operator.victoriametrics.com,resources=vmpodscrapes,verbs=delete
