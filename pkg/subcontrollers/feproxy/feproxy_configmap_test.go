// Copyright 2021-present, StarRocks Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package feproxy_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	srapi "github.com/StarRocks/starrocks-kubernetes-operator/pkg/apis/starrocks/v1"
	rutils "github.com/StarRocks/starrocks-kubernetes-operator/pkg/common/resource_utils"
	"github.com/StarRocks/starrocks-kubernetes-operator/pkg/k8sutils/fake"
	"github.com/StarRocks/starrocks-kubernetes-operator/pkg/subcontrollers/feproxy"
)

const customNginxConfig = `events {}
http {
  client_body_buffer_size 16m;
  server {
    listen 8080;
    resolver {{ .Resolver }} valid=10s;
    location /nginx/health { return 200; }
    location / {
      set $fe_service "{{ .FeServiceURL }}";
      proxy_pass $fe_service;
    }
    location @handle_redirect {
      if ($upstream_http_location ~ "{{ .FeSearchServiceName }}") { return 502; }
    }
  }
}
`

// The service domain suffix comes from operator flags, which tests do not set.
const feServiceLine = `set \$fe_service "http://starrockscluster-sample-fe-service\.default\.svc\.[a-z.]*:8030";`

func newFeProxyCluster(cmInfo srapi.ConfigMapInfo) *srapi.StarRocksCluster {
	return &srapi.StarRocksCluster{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "starrockscluster-sample",
			Namespace: "default",
		},
		Spec: srapi.StarRocksClusterSpec{
			StarRocksFeSpec: &srapi.StarRocksFeSpec{
				StarRocksComponentSpec: srapi.StarRocksComponentSpec{
					StarRocksLoadSpec: srapi.StarRocksLoadSpec{
						Replicas: rutils.GetInt32Pointer(1),
						Image:    "starrocks.com/fe:2.40",
					},
				},
			},
			StarRocksFeProxySpec: &srapi.StarRocksFeProxySpec{
				StarRocksLoadSpec: srapi.StarRocksLoadSpec{
					Replicas:      rutils.GetInt32Pointer(1),
					ConfigMapInfo: cmInfo,
				},
				Resolver: "10.0.0.10",
			},
		},
	}
}

func userConfigMap(key, value string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "fe-proxy-custom", Namespace: "default"},
		Data:       map[string]string{key: value},
	}
}

func syncConfigMap(t *testing.T, src *srapi.StarRocksCluster, objects ...runtime.Object) (string, error) {
	t.Helper()
	srapi.Register()
	k8sClient := fake.NewFakeClient(srapi.Scheme, append(objects, src)...)
	controller := feproxy.New(k8sClient, fake.GetEventRecorderFor(nil))
	return controller.SyncConfigMap(context.Background(), src)
}

func TestSyncConfigMap_Default(t *testing.T) {
	got, err := syncConfigMap(t, newFeProxyCluster(srapi.ConfigMapInfo{}))
	require.NoError(t, err)
	require.Contains(t, got, "resolver 10.0.0.10 valid=10s;")
	require.Regexp(t, feServiceLine, got)
	require.Contains(t, got, `if ($upstream_http_location ~ "starrockscluster-sample-fe-search")`)
	require.NotContains(t, got, "{{")
}

func TestSyncConfigMap_CustomTemplate(t *testing.T) {
	tests := []struct {
		name   string
		cmInfo srapi.ConfigMapInfo
		key    string
	}{
		{
			name:   "explicit resolveKey",
			cmInfo: srapi.ConfigMapInfo{ConfigMapName: "fe-proxy-custom", ResolveKey: "proxy.conf"},
			key:    "proxy.conf",
		},
		{
			name:   "resolveKey defaults to nginx.conf",
			cmInfo: srapi.ConfigMapInfo{ConfigMapName: "fe-proxy-custom"},
			key:    "nginx.conf",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := syncConfigMap(t, newFeProxyCluster(tt.cmInfo), userConfigMap(tt.key, customNginxConfig))
			require.NoError(t, err)
			require.Contains(t, got, "client_body_buffer_size 16m;")
			require.Contains(t, got, "resolver 10.0.0.10 valid=10s;")
			require.Regexp(t, feServiceLine, got)
			require.Contains(t, got, `~ "starrockscluster-sample-fe-search"`)
		})
	}
}

func TestSyncConfigMap_CustomTemplateErrors(t *testing.T) {
	cmInfo := srapi.ConfigMapInfo{ConfigMapName: "fe-proxy-custom", ResolveKey: "nginx.conf"}
	tests := []struct {
		name    string
		objects []runtime.Object
		errText string
	}{
		{name: "configMap missing", errText: "get fe proxy configMap fe-proxy-custom"},
		{
			name:    "key missing",
			objects: []runtime.Object{userConfigMap("other.conf", customNginxConfig)},
			errText: "has no key nginx.conf",
		},
		{
			name:    "unknown field",
			objects: []runtime.Object{userConfigMap("nginx.conf", "resolver {{ .Nope }};")},
			errText: "render fe proxy nginx.conf template",
		},
		{
			name:    "invalid template",
			objects: []runtime.Object{userConfigMap("nginx.conf", "resolver {{ .Resolver ;")},
			errText: "parse fe proxy nginx.conf template",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := syncConfigMap(t, newFeProxyCluster(cmInfo), tt.objects...)
			require.Error(t, err)
			require.Contains(t, err.Error(), tt.errText)
		})
	}
}

func TestRenderNginxConfig_DefaultHasNoLeftoverPlaceholders(t *testing.T) {
	got, err := feproxy.RenderNginxConfig(feproxy.DefaultNginxConfigTemplate, feproxy.NginxConfigData{
		Resolver: "r", FeServiceURL: "u", FeSearchServiceName: "s",
	})
	require.NoError(t, err)
	require.False(t, strings.Contains(got, "{{") || strings.Contains(got, "}}"))
}

func reconcileFeProxy(t *testing.T, src *srapi.StarRocksCluster, objects ...runtime.Object) appsv1.Deployment {
	t.Helper()
	ep := &corev1.Endpoints{
		ObjectMeta: metav1.ObjectMeta{Name: "starrockscluster-sample-fe-service", Namespace: "default"},
		Subsets:    []corev1.EndpointSubset{{Addresses: []corev1.EndpointAddress{{IP: "127.0.0.1"}}}},
	}
	r := newStarRocksClusterController(append(objects, src, ep)...)
	_, err := r.Reconcile(context.Background(), reconcile.Request{
		NamespacedName: types.NamespacedName{Namespace: "default", Name: "starrockscluster-sample"},
	})
	require.NoError(t, err)

	var deploy appsv1.Deployment
	require.NoError(t, r.Get(context.Background(),
		types.NamespacedName{Namespace: "default", Name: "starrockscluster-sample-fe-proxy"}, &deploy))
	var cm corev1.ConfigMap
	require.NoError(t, r.Get(context.Background(),
		types.NamespacedName{Namespace: "default", Name: "starrockscluster-sample-fe-proxy"}, &cm))
	require.Contains(t, cm.Data, feproxy.NginxConfigKey)
	return deploy
}

func TestFeProxy_ConfigHashAnnotation(t *testing.T) {
	deploy := reconcileFeProxy(t, newFeProxyCluster(srapi.ConfigMapInfo{}))
	require.NotContains(t, deploy.Spec.Template.Annotations, feproxy.NginxConfigHashAnnotation)

	cmInfo := srapi.ConfigMapInfo{ConfigMapName: "fe-proxy-custom", ResolveKey: "nginx.conf"}
	first := reconcileFeProxy(t, newFeProxyCluster(cmInfo), userConfigMap("nginx.conf", customNginxConfig))
	firstHash := first.Spec.Template.Annotations[feproxy.NginxConfigHashAnnotation]
	require.NotEmpty(t, firstHash)

	changed := strings.Replace(customNginxConfig, "16m", "32m", 1)
	second := reconcileFeProxy(t, newFeProxyCluster(cmInfo), userConfigMap("nginx.conf", changed))
	require.NotEqual(t, firstHash, second.Spec.Template.Annotations[feproxy.NginxConfigHashAnnotation])
}
