/*
Copyright 2026 Red Hat, Inc.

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

package controllers

import (
	"context"
	"errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"testing"

	metal3api "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	"github.com/metal3-io/baremetal-operator/pkg/provisioner"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

func mediaJournalFixture(t *testing.T) (*metal3api.BareMetalHost, *provisioner.LiveISOMedia) {
	t.Helper()
	host := &metal3api.BareMetalHost{ObjectMeta: metav1.ObjectMeta{Name: "host", Namespace: "test", UID: "host-uid"}}
	host.Spec.BMC.Address = "redfish-virtualmedia+https://example.com/redfish/v1/Systems/1"
	image := &metal3api.DataImage{ObjectMeta: metav1.ObjectMeta{UID: types.UID("dfc1dc07-cd2f-41fe-b41c-46cf5e74bf38"), Generation: 1}, Spec: metal3api.DataImageSpec{URL: "https://example.com/source/config.iso"}}
	format := "live-iso"
	boot := metal3api.Image{URL: "https://example.com/source/boot.iso", DiskFormat: &format}
	host.Spec.Image = &boot
	host.Status.HardwareProfile = "unknown"
	host.Status.Provisioning.ID = "33ce8659-7400-4c68-9535-d10766f07a58"
	claim := newImageClaim(host, image, boot)
	require.NoError(t, writeImageClaim(host, liveISODataImageAnnotation, claim))
	media := &provisioner.LiveISOMedia{Version: 1, NodeID: host.Status.Provisioning.ID, MediaID: string(image.UID), BootSourceSHA256: provisioner.MediaURLSHA256(boot.URL), ConfigurationSourceSHA256: provisioner.MediaURLSHA256(image.Spec.URL), BootMediaSHA256: provisioner.MediaURLSHA256("published-boot.iso"), ConfigurationMediaSHA256: provisioner.MediaURLSHA256("published-config.iso")}
	return host, media
}

func TestDurableMediaJournal(t *testing.T) {
	host, media := mediaJournalFixture(t)
	recovery, err := liveISORecovery(host)
	require.NoError(t, err)
	require.Nil(t, recovery.Media)
	changed, err := writeLiveISOMedia(host, media)
	require.NoError(t, err)
	require.True(t, changed)
	// A fresh object/reconcile recovers the same plan from the annotation.
	restored := host.DeepCopy()
	recovery, err = liveISORecovery(restored)
	require.NoError(t, err)
	require.Equal(t, media, recovery.Media)
	changed, err = writeLiveISOMedia(restored, media)
	require.NoError(t, err)
	require.False(t, changed)
	other := *media
	other.ConfigurationMediaSHA256 = provisioner.MediaURLSHA256("replacement.iso")
	_, err = writeLiveISOMedia(restored, &other)
	require.ErrorContains(t, err, "publication identity changed")
	claim, err := readLiveISODataImage(restored)
	require.NoError(t, err)
	claim.URL = "https://example.com/other-attempt/config.iso"
	require.NoError(t, writeImageClaim(restored, liveISODataImageAnnotation, claim))
	_, err = liveISORecovery(restored)
	require.ErrorContains(t, err, "deployment identity changed")
}

func TestRecoveryRejectsChangedNodeOrMissingClaim(t *testing.T) {
	host, media := mediaJournalFixture(t)
	_, err := writeLiveISOMedia(host, media)
	require.NoError(t, err)
	host.Status.Provisioning.ID = "b819a94f-acfb-498a-b048-58b58acfb8b5"
	_, err = liveISORecovery(host)
	require.Error(t, err)
	delete(host.Annotations, liveISODataImageAnnotation)
	_, err = liveISORecovery(host)
	require.ErrorContains(t, err, "no deployment claim")
}

type shutdownProvisioner struct {
	*mockProvisioner
	adoptCalls int
}

func (p *shutdownProvisioner) Adopt(context.Context, provisioner.AdoptData, bool) (provisioner.Result, error) {
	p.adoptCalls++
	return provisioner.Result{ErrorMessage: "Cannot validate image information"}, nil
}

func TestOwnedShutdownDoesNotDependOnAdoption(t *testing.T) {
	host, _ := mediaJournalFixture(t)
	host.Spec.Online = false
	host.Status.PoweredOn = true
	prov := &shutdownProvisioner{mockProvisioner: newMockProvisioner()}
	r := &BareMetalHostReconciler{}
	_ = r.actionManageSteadyState(t.Context(), prov, &reconcileInfo{host: host, log: logf.Log})
	require.True(t, prov.calledNoError("PowerOff"))
	require.Zero(t, prov.adoptCalls)
}

type publicationPlanProvisioner struct {
	*mockProvisioner
	plan   *provisioner.LiveISOMedia
	inputs []provisioner.ProvisionData
}

func (p *publicationPlanProvisioner) Provision(_ context.Context, data provisioner.ProvisionData, _ bool) (provisioner.Result, error) {
	p.inputs = append(p.inputs, data)
	return provisioner.Result{Dirty: true, Media: p.plan}, nil
}

func TestControllerPersistsMediaBeforeAcknowledging(t *testing.T) {
	for _, failUpdate := range []bool{false, true} {
		t.Run(map[bool]string{false: "saved", true: "API write fails"}[failUpdate], func(t *testing.T) {
			host, media := mediaJournalFixture(t)
			image := &metal3api.DataImage{ObjectMeta: metav1.ObjectMeta{Name: host.Name, Namespace: host.Namespace, UID: types.UID(media.MediaID), Generation: 1, Finalizers: []string{metal3api.DataImageFinalizer}}, Spec: metal3api.DataImageSpec{URL: "https://example.com/source/config.iso"}}
			claim, err := readLiveISODataImage(host)
			require.NoError(t, err)
			require.NoError(t, writeImageClaim(image, deploymentDataImageOwnerAnnotation, claim))
			scheme := runtime.NewScheme()
			require.NoError(t, metal3api.AddToScheme(scheme))
			builder := fakeclient.NewClientBuilder().WithScheme(scheme).WithObjects(host, image)
			if failUpdate {
				builder = builder.WithInterceptorFuncs(interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if obj.GetAnnotations()[liveISOMediaAnnotation] != "" {
						return errors.New("Kubernetes API unavailable")
					}
					return c.Update(ctx, obj, opts...)
				}})
			}
			reconciler := &BareMetalHostReconciler{Client: builder.Build()}
			prov := &publicationPlanProvisioner{mockProvisioner: newMockProvisioner(), plan: media}
			key := client.ObjectKeyFromObject(host)
			current := &metal3api.BareMetalHost{}
			require.NoError(t, reconciler.Get(t.Context(), key, current))
			result := reconciler.actionProvisioning(t.Context(), prov, &reconcileInfo{host: current, log: logf.Log, request: ctrl.Request{NamespacedName: key}})
			require.Len(t, prov.inputs, 1)
			require.Nil(t, prov.inputs[0].Media)
			stored := &metal3api.BareMetalHost{}
			require.NoError(t, reconciler.Get(t.Context(), key, stored))
			if failUpdate {
				require.IsType(t, actionError{}, result)
				require.Empty(t, stored.Annotations[liveISOMediaAnnotation])
				return
			}
			require.IsType(t, actionContinue{}, result)
			recovered, err := liveISORecovery(stored)
			require.NoError(t, err)
			require.Equal(t, media, recovered.Media)
			_ = reconciler.actionProvisioning(t.Context(), prov, &reconcileInfo{host: stored, log: logf.Log, request: ctrl.Request{NamespacedName: key}})
			require.Len(t, prov.inputs, 2)
			require.Equal(t, media, prov.inputs[1].Media)
		})
	}
}
