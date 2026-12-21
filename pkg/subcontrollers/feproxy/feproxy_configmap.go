package feproxy

import (
	"bytes"
	"context"
	"fmt"
	"text/template"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	cmdconfig "github.com/StarRocks/starrocks-kubernetes-operator/cmd/config"
	srapi "github.com/StarRocks/starrocks-kubernetes-operator/pkg/apis/starrocks/v1"
	rutils "github.com/StarRocks/starrocks-kubernetes-operator/pkg/common/resource_utils"
	"github.com/StarRocks/starrocks-kubernetes-operator/pkg/k8sutils"
	"github.com/StarRocks/starrocks-kubernetes-operator/pkg/k8sutils/load"
	"github.com/StarRocks/starrocks-kubernetes-operator/pkg/k8sutils/templates/service"
	"github.com/StarRocks/starrocks-kubernetes-operator/pkg/subcontrollers/fe"
)

const (
	// NginxConfigKey is the key of nginx.conf in the ConfigMap the operator mounts at /etc/nginx.
	NginxConfigKey = "nginx.conf"

	// NginxConfigHashAnnotation is set on the fe proxy pod template when the nginx.conf comes from
	// spec.configMapInfo, so that a change to the user's template rolls the Deployment.
	NginxConfigHashAnnotation = "app.starrocks.components/fe-proxy-config-hash"
)

// NginxConfigData holds the values the operator substitutes into an nginx.conf template.
// A user template set through spec.configMapInfo can reference them as Go template fields,
// e.g. {{ .Resolver }}.
type NginxConfigData struct {
	// Resolver is the DNS resolver nginx uses, spec.resolver or kube-dns by default.
	Resolver string
	// FeServiceURL is the URL of the FE external service, e.g. http://<cluster>-fe-service.<ns>.svc.cluster.local:8030.
	FeServiceURL string
	// FeSearchServiceName is the FE search (headless) service name. A 307 whose Location contains it
	// points at an FE, any other Location points at a BE/CN.
	FeSearchServiceName string
}

// DefaultNginxConfigTemplate is the nginx.conf the operator renders when spec.configMapInfo is not set.
// It is a good starting point for a custom template.
const DefaultNginxConfigTemplate = `
pid   /tmp/nginx.pid;
worker_processes 4;
include /usr/share/nginx/modules/*.conf;
events {
  worker_connections 256;
}

http {
  sendfile            on;
  tcp_nopush          on;
  tcp_nodelay         on;
  keepalive_timeout   65;
  types_hash_max_size 2048;
  client_max_body_size 0;
  ignore_invalid_headers off;
  underscores_in_headers on;
  proxy_read_timeout 600s;
  proxy_http_version 1.1;

  client_body_temp_path /tmp/client_temp;
  proxy_temp_path       /tmp/proxy_temp_path;
  fastcgi_temp_path     /tmp/fastcgi_temp;
  uwsgi_temp_path       /tmp/uwsgi_temp;
  scgi_temp_path        /tmp/scgi_temp;

  default_type        application/octet-stream;

  server {
    listen 8080;
    resolver {{ .Resolver }} valid=10s;
    proxy_intercept_errors on;
    recursive_error_pages on;

    location /nginx/health {
      access_log off;
      return 200;
    }

    location / {
      set $fe_service "{{ .FeServiceURL }}";
      proxy_pass $fe_service;
      proxy_set_header Expect $http_expect;
      proxy_set_header Host $host;
      proxy_set_header X-Real-IP $remote_addr;
      proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
      error_page 307 = @handle_redirect;
    }

    location /api/transaction/load {
      set $fe_service "{{ .FeServiceURL }}";
      proxy_pass $fe_service;
      proxy_pass_request_body off;
      proxy_set_header Content-Length "";
      proxy_set_header Expect $http_expect;
      proxy_set_header Host $host;
      proxy_set_header X-Real-IP $remote_addr;
      proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
      error_page 307 = @handle_redirect;
    }

    location ~ ^/api/.*/.*/_stream_load$ {
      set $fe_service "{{ .FeServiceURL }}";
      proxy_pass $fe_service;
      proxy_pass_request_body off;
      proxy_set_header Content-Length "";
      proxy_set_header Expect $http_expect;
      proxy_set_header Host $host;
      proxy_set_header X-Real-IP $remote_addr;
      proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
      error_page 307 = @handle_redirect;
    }

    location @handle_redirect {
      if ($upstream_http_location ~ "{{ .FeSearchServiceName }}") {
        rewrite ^ /_redirect_to_fe last;
      }
      if ($upstream_http_location !~ "{{ .FeSearchServiceName }}") {
        rewrite ^ /_redirect_to_others last;
      }
    }

    location /_redirect_to_fe {
      set $redirect_uri '$upstream_http_location';
      proxy_pass $redirect_uri;
      proxy_set_header Expect $http_expect;
      proxy_pass_request_body off;
      proxy_set_header Content-Length "";
      proxy_set_header Host $host;
      proxy_set_header X-Real-IP $remote_addr;
      proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
      error_page 307 = @handle_redirect;
    }

    location /_redirect_to_others {
      set $redirect_uri '$upstream_http_location';
      proxy_pass $redirect_uri;
      proxy_set_header Expect $http_expect;
      proxy_pass_request_body on;
      proxy_set_header Host $host;
      proxy_set_header X-Real-IP $remote_addr;
      proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
      error_page 307 = @handle_redirect;
    }
  }
}
`

// RenderNginxConfig renders an nginx.conf template with the given data.
func RenderNginxConfig(text string, data NginxConfigData) (string, error) {
	tmpl, err := template.New(NginxConfigKey).Option("missingkey=error").Parse(text)
	if err != nil {
		return "", fmt.Errorf("parse fe proxy nginx.conf template: %w", err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("render fe proxy nginx.conf template: %w", err)
	}
	return buf.String(), nil
}

// nginxConfigTemplate returns the nginx.conf template for the fe proxy: the content of
// spec.configMapInfo when it is set, otherwise DefaultNginxConfigTemplate.
func (controller *FeProxyController) nginxConfigTemplate(ctx context.Context, src *srapi.StarRocksCluster) (string, error) {
	cmInfo := src.Spec.StarRocksFeProxySpec.ConfigMapInfo
	if cmInfo.ConfigMapName == "" {
		return DefaultNginxConfigTemplate, nil
	}

	key := cmInfo.ResolveKey
	if key == "" {
		key = NginxConfigKey
	}
	configMap, err := k8sutils.GetConfigMap(ctx, controller.k8sClient, src.Namespace, cmInfo.ConfigMapName)
	if err != nil {
		return "", fmt.Errorf("get fe proxy configMap %s: %w", cmInfo.ConfigMapName, err)
	}
	text, ok := configMap.Data[key]
	if !ok {
		return "", fmt.Errorf("fe proxy configMap %s has no key %s", cmInfo.ConfigMapName, key)
	}
	return text, nil
}

// SyncConfigMap renders the fe proxy nginx.conf into the ConfigMap the operator owns and returns the
// rendered content.
func (controller *FeProxyController) SyncConfigMap(ctx context.Context, src *srapi.StarRocksCluster) (string, error) {
	feProxySpec := src.Spec.StarRocksFeProxySpec

	feSpec := src.Spec.StarRocksFeSpec
	config, err := fe.GetFEConfig(ctx, controller.k8sClient, feSpec, src.Namespace)
	if err != nil {
		return "", err
	}
	httpPort := rutils.GetPort(config, rutils.HTTP_PORT)

	feExternalServiceName := service.ExternalServiceName(src.Name, feSpec)
	resolver := feProxySpec.Resolver
	if resolver == "" {
		resolver = fmt.Sprintf("%s.%s", "kube-dns.kube-system", cmdconfig.GetServiceDomainSuffix())
	}
	data := NginxConfigData{
		Resolver: resolver,
		FeServiceURL: fmt.Sprintf("http://%s.%s.%s:%d",
			feExternalServiceName, src.GetNamespace(), cmdconfig.GetServiceDomainSuffix(), httpPort),
		FeSearchServiceName: service.SearchServiceName(src.Name, feSpec),
	}

	text, err := controller.nginxConfigTemplate(ctx, src)
	if err != nil {
		return "", err
	}
	nginxConfig, err := RenderNginxConfig(text, data)
	if err != nil {
		return "", err
	}

	or := metav1.NewControllerRef(src, src.GroupVersionKind())
	configmap := corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:            load.Name(src.Name, feProxySpec),
			Namespace:       src.Namespace,
			Labels:          load.Labels(src.Name, feProxySpec),
			OwnerReferences: []metav1.OwnerReference{*or},
		},
		Data: map[string]string{
			NginxConfigKey: nginxConfig,
		},
	}

	return nginxConfig, k8sutils.ApplyConfigMap(ctx, controller.k8sClient, &configmap)
}
