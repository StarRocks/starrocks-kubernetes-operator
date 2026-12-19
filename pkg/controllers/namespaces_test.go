package controllers

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	v1 "github.com/StarRocks/starrocks-kubernetes-operator/pkg/apis/starrocks/v1"
	"github.com/StarRocks/starrocks-kubernetes-operator/pkg/k8sutils/fake"
)

func TestParseNamespaces(t *testing.T) {
	tests := []struct {
		name       string
		namespaces string
		want       []string
	}{
		{name: "empty means all namespaces", namespaces: "", want: nil},
		{name: "only separators and spaces", namespaces: " , ,", want: nil},
		{name: "single namespace", namespaces: "ns-a", want: []string{"ns-a"}},
		{name: "multiple namespaces", namespaces: "ns-a,ns-b", want: []string{"ns-a", "ns-b"}},
		{name: "spaces, empty entries and duplicates", namespaces: " ns-a , ,ns-b,ns-a ", want: []string{"ns-a", "ns-b"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, ParseNamespaces(tt.namespaces))
		})
	}
}

func TestSetWatchNamespaces(t *testing.T) {
	tests := []struct {
		name          string
		namespaces    []string
		wantNamespace string
		wantNewCache  bool
	}{
		{name: "all namespaces", namespaces: nil, wantNamespace: "", wantNewCache: false},
		{name: "single namespace", namespaces: []string{"ns-a"}, wantNamespace: "ns-a", wantNewCache: false},
		{name: "multiple namespaces", namespaces: []string{"ns-a", "ns-b"}, wantNamespace: "", wantNewCache: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := ctrl.Options{}
			SetWatchNamespaces(&opts, tt.namespaces)
			assert.Equal(t, tt.wantNamespace, opts.Namespace)
			assert.Equal(t, tt.wantNewCache, opts.NewCache != nil)
		})
	}
}

func TestWatchMultipleNamespaces(t *testing.T) {
	v1.Register()
	env := fake.NewEnvironment(fake.WithClusterCRD())
	mgr := fake.NewManager(env, func(o *manager.Options) {
		SetWatchNamespaces(o, []string{"ns-a", "ns-b"})
	})
	defer func() {
		assert.Nil(t, env.Stop())
	}()

	ctx := context.Background()
	direct, err := client.New(env.Config, client.Options{Scheme: v1.Scheme})
	assert.Nil(t, err)
	for _, ns := range []string{"ns-a", "ns-b", "ns-c"} {
		assert.Nil(t, direct.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
		assert.Nil(t, direct.Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cm", Namespace: ns}}))
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		_ = mgr.Start(ctx)
	}()
	assert.True(t, mgr.GetCache().WaitForCacheSync(ctx))

	for _, ns := range []string{"ns-a", "ns-b"} {
		assert.Eventually(t, func() bool {
			return mgr.GetClient().Get(ctx, types.NamespacedName{Namespace: ns, Name: "cm"}, &corev1.ConfigMap{}) == nil
		}, 10*time.Second, 100*time.Millisecond, "namespace %s should be watched", ns)
	}

	// ns-c is not watched, the cache refuses to serve it.
	err = mgr.GetClient().Get(ctx, types.NamespacedName{Namespace: "ns-c", Name: "cm"}, &corev1.ConfigMap{})
	assert.NotNil(t, err)

	// listing across namespaces only returns objects from the watched namespaces.
	cms := &corev1.ConfigMapList{}
	assert.Nil(t, mgr.GetClient().List(ctx, cms))
	for i := range cms.Items {
		assert.Contains(t, []string{"ns-a", "ns-b"}, cms.Items[i].Namespace)
	}
}
