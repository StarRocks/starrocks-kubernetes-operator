package controllers

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	controllerruntime "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/manager"

	v1 "github.com/StarRocks/starrocks-kubernetes-operator/pkg/apis/starrocks/v1"
	"github.com/StarRocks/starrocks-kubernetes-operator/pkg/k8sutils/fake"
)

func TestSetupClusterReconciler(t *testing.T) {
	type args struct {
		mgr controllerruntime.Manager
	}
	tests := []struct {
		name    string
		args    args
		wantErr bool
	}{
		{
			name: "test setup cluster reconciler",
			args: args{
				mgr: func() controllerruntime.Manager {
					env := fake.NewEnvironment(fake.WithClusterCRD())
					defer func() {
						err := env.Stop()
						assert.Nil(t, err)
					}()
					return fake.NewManager(env)
				}(),
			},
			wantErr: false,
		},
	}

	v1.Register()

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := SetupClusterReconciler(tt.args.mgr, ""); (err != nil) != tt.wantErr {
				t.Errorf("SetupClusterReconciler() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestSetupWarehouseReconciler(t *testing.T) {
	env1 := fake.NewEnvironment(fake.WithClusterCRD())
	env2 := fake.NewEnvironment(fake.WithClusterCRD(), fake.WithWarehouseCRD())
	defer func() {
		err := env1.Stop()
		assert.Nil(t, err)
		err = env2.Stop()
		assert.Nil(t, err)
	}()

	type args struct {
		mgr controllerruntime.Manager
	}
	tests := []struct {
		name    string
		args    args
		wantErr bool
	}{
		{
			name: "test setup warehouse reconciler with no warehouse CRD",
			args: args{
				mgr: func() controllerruntime.Manager {
					env1 = fake.NewEnvironment(fake.WithClusterCRD())
					return fake.NewManager(env1)
				}(),
			},
			wantErr: false,
		},
		{
			name: "test setup warehouse reconciler with warehouse CRD",
			args: args{
				mgr: func() controllerruntime.Manager {
					return fake.NewManager(env2)
				}(),
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := SetupWarehouseReconciler(tt.args.mgr, ""); (err != nil) != tt.wantErr {
				t.Errorf("SetupWarehouseReconciler() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestSetupWarehouseReconcilerWithoutRBAC makes sure that detecting the StarRocksWarehouse CRD needs no RBAC
// permission, e.g. when the operator only has namespace-scoped permissions.
func TestSetupWarehouseReconcilerWithoutRBAC(t *testing.T) {
	v1.Register()
	for _, withWarehouseCRD := range []bool{false, true} {
		t.Run(fmt.Sprintf("withWarehouseCRD=%v", withWarehouseCRD), func(t *testing.T) {
			crds := []fake.WithCRD{fake.WithClusterCRD()}
			if withWarehouseCRD {
				crds = append(crds, fake.WithWarehouseCRD())
			}
			env := fake.NewEnvironment(crds...)
			t.Cleanup(func() {
				assert.Nil(t, env.Stop())
			})
			_, err := env.Start()
			require.NoError(t, err)

			// a user without any RoleBinding or ClusterRoleBinding, so listing StarRocksWarehouses is forbidden.
			user, err := env.AddUser(envtest.User{Name: "no-rbac", Groups: []string{"system:authenticated"}}, nil)
			require.NoError(t, err)
			mgr, err := manager.New(user.Config(), manager.Options{MetricsBindAddress: "0", Scheme: v1.Scheme})
			require.NoError(t, err)

			err = mgr.GetAPIReader().List(context.Background(), &v1.StarRocksWarehouseList{})
			if withWarehouseCRD {
				assert.True(t, apierrors.IsForbidden(err), "expected forbidden, got %v", err)
			}
			assert.Nil(t, SetupWarehouseReconciler(mgr, ""))
		})
	}
}

type Reader struct {
	hasWarehouseCRD bool
}

func (r Reader) Get(_ context.Context, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
	return nil
}

func (r Reader) List(_ context.Context, _ client.ObjectList, _ ...client.ListOption) error {
	if r.hasWarehouseCRD {
		return nil
	}
	return &meta.NoKindMatchError{}
}

var _ client.Reader = &Reader{}
