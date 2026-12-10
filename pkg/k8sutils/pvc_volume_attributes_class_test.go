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

package k8sutils_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	srapi "github.com/StarRocks/starrocks-kubernetes-operator/pkg/apis/starrocks/v1"
	"github.com/StarRocks/starrocks-kubernetes-operator/pkg/k8sutils"
)

type pvcPatchRecorder struct {
	client.Client
	pvcs        []unstructured.Unstructured
	listOptions client.ListOptions
	patches     map[string]string
}

func (r *pvcPatchRecorder) List(_ context.Context, list client.ObjectList, opts ...client.ListOption) error {
	r.listOptions.ApplyOptions(opts)
	list.(*unstructured.UnstructuredList).Items = r.pvcs
	return nil
}

func (r *pvcPatchRecorder) Patch(_ context.Context, obj client.Object, patch client.Patch, _ ...client.PatchOption) error {
	data, err := patch.Data(obj)
	if err != nil {
		return err
	}
	r.patches[obj.GetName()] = string(data)
	return nil
}

func pvc(name, volumeAttributesClassName string, phase corev1.PersistentVolumeClaimPhase) unstructured.Unstructured {
	u := unstructured.Unstructured{Object: map[string]any{
		"spec":   map[string]any{},
		"status": map[string]any{"phase": string(phase)},
	}}
	u.SetName(name)
	if volumeAttributesClassName != "" {
		u.Object["spec"].(map[string]any)["volumeAttributesClassName"] = volumeAttributesClassName
	}
	return u
}

func TestPatchPVCVolumeAttributesClass(t *testing.T) {
	fast := "fast"
	recorder := &pvcPatchRecorder{
		pvcs: []unstructured.Unstructured{
			pvc("cn-data-kube-starrocks-cn-0", "", corev1.ClaimBound),
			pvc("cn-data-kube-starrocks-cn-1", "slow", corev1.ClaimBound),
			pvc("cn-data-kube-starrocks-cn-2", fast, corev1.ClaimBound),
			pvc("cn-data-kube-starrocks-cn-3", "", corev1.ClaimPending),
			pvc("cn-log-kube-starrocks-cn-0", "", corev1.ClaimBound),
			pvc("cn-data-kube-starrocks-cn-other-0", "", corev1.ClaimBound),
		},
		patches: map[string]string{},
	}
	sts := &appsv1.StatefulSet{
		ObjectMeta: metav1.ObjectMeta{Name: "kube-starrocks-cn", Namespace: "starrocks"},
		Spec: appsv1.StatefulSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app.kubernetes.io/component": "cn"}},
		},
	}
	volumes := []srapi.StorageVolume{
		{Name: "cn-data", VolumeAttributesClassName: &fast},
		{Name: "cn-log"},
	}

	require.NoError(t, k8sutils.PatchPVCVolumeAttributesClass(context.Background(), recorder, sts, volumes))

	require.Equal(t, "starrocks", recorder.listOptions.Namespace)
	require.Equal(t, "app.kubernetes.io/component=cn", recorder.listOptions.LabelSelector.String())
	require.Equal(t, map[string]string{
		"cn-data-kube-starrocks-cn-0": `{"spec":{"volumeAttributesClassName":"fast"}}`,
		"cn-data-kube-starrocks-cn-1": `{"spec":{"volumeAttributesClassName":"fast"}}`,
	}, recorder.patches)
}
