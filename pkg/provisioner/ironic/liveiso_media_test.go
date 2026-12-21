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

package ironic

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-logr/logr"
	"github.com/gophercloud/gophercloud/v2"
	"github.com/gophercloud/gophercloud/v2/openstack/baremetal/v1/nodes"
	metal3api "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	"github.com/metal3-io/baremetal-operator/pkg/hardwareutils/bmc"
	"github.com/metal3-io/baremetal-operator/pkg/provisioner"
	"github.com/metal3-io/baremetal-operator/pkg/provisioner/ironic/clients"
	"github.com/metal3-io/baremetal-operator/pkg/provisioner/ironic/testserver"
	"github.com/stretchr/testify/require"
)

const recoveryNodeID = "33ce8659-7400-4c68-9535-d10766f07a58"
const recoveryMediaID = "dfc1dc07-cd2f-41fe-b41c-46cf5e74bf38"
const recoveryBoot = "https://example.com/attempt/boot.iso"
const recoveryConfiguration = "https://example.com/attempt/config.iso"

func recoveryIdentity() *provisioner.LiveISOMedia {
	return &provisioner.LiveISOMedia{
		Version: 1, NodeID: recoveryNodeID, MediaID: recoveryMediaID,
		BootSourceSHA256: provisioner.MediaURLSHA256(recoveryBoot), ConfigurationSourceSHA256: provisioner.MediaURLSHA256(recoveryConfiguration),
		BootMediaSHA256: provisioner.MediaURLSHA256("published-boot.iso"), ConfigurationMediaSHA256: provisioner.MediaURLSHA256("published-config.iso"),
	}
}

func TestRestoreLiveISOInfo(t *testing.T) {
	for _, cleanup := range []bool{false, true} {
		recovery := &provisioner.LiveISORecovery{BootURL: recoveryBoot, ConfigurationURL: recoveryConfiguration, Protocol: 1, MediaID: recoveryMediaID, Media: recoveryIdentity(), Cleanup: cleanup}
		p := &ironicProvisioner{log: logr.Discard()}
		node := &nodes.Node{UUID: recoveryNodeID}
		updater := clients.UpdateOptsBuilder(logr.Discard())
		require.NoError(t, p.restoreLiveISOInfo(updater, node, provisioner.ManagementAccessData{LiveISO: recovery}))
		changes := map[string]any{}
		for _, op := range updater.Updates {
			operation := op.(nodes.UpdateOperation)
			changes[operation.Path] = operation.Value
		}
		require.Equal(t, recoveryBoot, changes["/instance_info/boot_iso"])
		require.Equal(t, recoveryConfiguration, changes["/instance_info/configdrive"])
		require.Equal(t, true, changes["/instance_info/ramdisk_configuration_required"])
		require.Equal(t, float64(1), changes["/instance_info/ramdisk_media_ownership_version"])
		require.Equal(t, cleanup, changes["/instance_info/ramdisk_media_cleanup"])
		require.Equal(t, "ramdisk", changes["/deploy_interface"])
	}
}

func TestRestoreLiveISOInfoDoesNotLoopOnMaskedURLOrJSONNumbers(t *testing.T) {
	recovery := &provisioner.LiveISORecovery{BootURL: recoveryBoot, ConfigurationURL: recoveryConfiguration, Protocol: 1, MediaID: recoveryMediaID, Media: recoveryIdentity()}
	data := provisioner.ManagementAccessData{LiveISO: recovery}
	info := liveISORecoveryInfo(recovery)
	info["capabilities"] = map[string]string{}
	raw, err := json.Marshal(info)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	decoded["configdrive"] = "******"
	node := &nodes.Node{UUID: recoveryNodeID, DeployInterface: "ramdisk", InstanceInfo: decoded}
	updater := clients.UpdateOptsBuilder(logr.Discard())
	require.NoError(t, (&ironicProvisioner{}).restoreLiveISOInfo(updater, node, data))
	require.Empty(t, updater.Updates)
}

func TestMediaReleaseRequiresPhysicalProof(t *testing.T) {
	for _, tc := range []struct {
		name, body, power             string
		released, failure, noIdentity bool
	}{
		{name: "empty slots", body: `[{"inserted":false},{"inserted":false}]`, released: true},
		{name: "lost DB still-mounted boot", body: `[{"inserted":true,"image":"published-boot.iso"},{"inserted":false}]`},
		{name: "lost DB still-mounted configuration", body: `[{"inserted":true,"image":"published-config.iso"}]`},
		{name: "unrelated media preserved", body: `[{"inserted":true,"image":"other-deployment.iso"}]`, released: true},
		{name: "unknown insertion", body: `[{"image":"published-config.iso"}]`, failure: true},
		{name: "unknown media identity", body: `[{"inserted":true}]`, failure: true},
		{name: "empty response", body: `[]`, failure: true},
		{name: "no journal cannot release inserted media", body: `[{"inserted":true,"image":"published-boot.iso"}]`, noIdentity: true, failure: true},
		{name: "no journal before attachment", body: `[{"inserted":false}]`, noIdentity: true, released: true},
		{name: "power-on blocks release", power: powerOn, body: `[{"inserted":false}]`, failure: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				require.Equal(t, http.MethodGet, req.Method)
				require.Equal(t, "/v1/nodes/"+recoveryNodeID+"/vmedia", req.URL.Path)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			power := powerOff
			if tc.power != "" {
				power = tc.power
			}
			node := &nodes.Node{UUID: recoveryNodeID, PowerState: power, InstanceInfo: map[string]any{"boot_iso": recoveryBoot, "ramdisk_media_id": recoveryMediaID, "ramdisk_configuration_source_sha256": provisioner.MediaURLSHA256(recoveryConfiguration)}}
			if !tc.noIdentity {
				node.InstanceInfo[mediaIdentityKey] = mediaMap(recoveryIdentity())
			}
			p := &ironicProvisioner{availableFeatures: clients.AvailableFeatures{MaxVersion: 95}, client: &gophercloud.ServiceClient{ProviderClient: &gophercloud.ProviderClient{HTTPClient: *server.Client()}, Endpoint: server.URL + "/v1/"}}
			released, err := p.mediaReleased(t.Context(), node)
			require.Equal(t, tc.released, released)
			if tc.failure {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestHeldDeploymentNeedsDurableAcknowledgement(t *testing.T) {
	for _, saved := range []bool{false, true} {
		t.Run(map[bool]string{false: "before journal", true: "after journal"}[saved], func(t *testing.T) {
			requests := []string{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				requests = append(requests, req.Method+" "+req.URL.Path)
				switch req.Method {
				case http.MethodPatch:
					var ops []nodes.UpdateOperation
					require.NoError(t, json.NewDecoder(req.Body).Decode(&ops))
					require.Len(t, ops, 1)
					require.Equal(t, "/instance_info/ramdisk_media_identity", ops[0].Path)
					_ = json.NewEncoder(w).Encode(nodes.Node{UUID: recoveryNodeID})
				case http.MethodPut:
					var opts map[string]any
					require.NoError(t, json.NewDecoder(req.Body).Decode(&opts))
					require.Equal(t, "unhold", opts["target"])
					w.WriteHeader(http.StatusAccepted)
				default:
					t.Fatalf("unexpected method %s", req.Method)
				}
			}))
			defer server.Close()
			node := &nodes.Node{UUID: recoveryNodeID, ProvisionState: string(nodes.DeployHold), DeployStep: map[string]any{"step": "hold"}, InstanceInfo: map[string]any{mediaOwnershipVersion: float64(1)}, DriverInternalInfo: map[string]any{"ramdisk_virtual_media": map[string]any{"identity": mediaMap(recoveryIdentity())}}}
			p := &ironicProvisioner{log: logr.Discard(), client: &gophercloud.ServiceClient{ProviderClient: &gophercloud.ProviderClient{HTTPClient: *server.Client()}, Endpoint: server.URL + "/v1/"}}
			data := provisioner.ProvisionData{Image: metal3api.Image{URL: recoveryBoot, DiskFormat: ptrToLiveISO()}, DataImageURL: recoveryConfiguration, MediaID: recoveryMediaID}
			if saved {
				data.Media = recoveryIdentity()
			}
			result, err := p.acknowledgeLiveISOMedia(t.Context(), node, data)
			require.NoError(t, err)
			if !saved {
				require.Empty(t, requests)
				require.Equal(t, recoveryIdentity(), result.Media)
			} else {
				require.Equal(t, []string{"PATCH /v1/nodes/" + recoveryNodeID, "PUT /v1/nodes/" + recoveryNodeID + "/states/provision"}, requests)
				require.Nil(t, result.Media)
			}
		})
	}
}

func ptrToLiveISO() *string { value := "live-iso"; return &value }

func TestEnrollmentRecoveryKeepsOriginalUUID(t *testing.T) {
	host := makeHost()
	host.Status.Provisioning.ID = recoveryNodeID
	var created *nodes.Node
	api := testserver.NewIronic(t).WithDrivers().CreateNodes(func(n nodes.Node) { created = &n })
	api.Start()
	defer api.Stop()
	p, err := newProvisionerWithSettings(host, bmc.Credentials{}, func(string, string) {}, api.Endpoint(), clients.AuthConfig{Type: clients.NoAuth})
	require.NoError(t, err)
	access, err := p.bmcAccess()
	require.NoError(t, err)
	_, retry, err := p.enrollNode(t.Context(), provisioner.ManagementAccessData{LiveISO: &provisioner.LiveISORecovery{BootURL: recoveryBoot, ConfigurationURL: recoveryConfiguration, MediaID: recoveryMediaID, Protocol: 1}}, access, access.DriverInfo(bmc.Credentials{}))
	require.NoError(t, err)
	require.False(t, retry)
	require.NotNil(t, created)
	require.Equal(t, recoveryNodeID, created.UUID)
	require.Equal(t, "ramdisk", created.DeployInterface)
}

func TestUnrelatedAdoptionFailureRetainsPolling(t *testing.T) {
	p := &ironicProvisioner{nodeID: recoveryNodeID, log: logr.Discard(), cachedNode: &nodes.Node{UUID: recoveryNodeID, ProvisionState: string(nodes.AdoptFail)}}
	result, err := p.Provision(t.Context(), provisioner.ProvisionData{Image: metal3api.Image{URL: recoveryBoot, DiskFormat: ptrToLiveISO()}}, false)
	require.NoError(t, err)
	require.True(t, result.Dirty)
	require.Equal(t, longRetryDelay, result.RequeueAfter)
	require.Empty(t, result.ErrorMessage)
}

func TestActiveDeploymentCannotSkipDurableBarrier(t *testing.T) {
	p := &ironicProvisioner{nodeID: recoveryNodeID, log: logr.Discard(), cachedNode: &nodes.Node{UUID: recoveryNodeID, ProvisionState: string(nodes.Active)}}
	result, err := p.Provision(t.Context(), provisioner.ProvisionData{Image: metal3api.Image{URL: recoveryBoot, DiskFormat: ptrToLiveISO()}, DataImageURL: recoveryConfiguration, MediaID: recoveryMediaID}, false)
	require.NoError(t, err)
	require.Contains(t, result.ErrorMessage, "without durable publication acknowledgement")
}

func TestDurableMediaCannotSelectAnotherDeployInterface(t *testing.T) {
	data := provisioner.ProvisionData{Image: metal3api.Image{URL: recoveryBoot, DiskFormat: ptrToLiveISO()}, DataImageURL: recoveryConfiguration, MediaID: recoveryMediaID, CustomDeploy: &metal3api.CustomDeploy{Method: "start_assisted_install"}}
	require.ErrorContains(t, validateProvisionData(data), "without custom deployment")
	data.MediaID = ""
	require.NoError(t, validateProvisionData(data))
	data.MediaID = recoveryMediaID
	data.CustomDeploy = nil
	data.DataImageURL = ""
	require.Error(t, validateProvisionData(data))
}

func TestHeldDeploymentCancellationAbortsWithoutBoot(t *testing.T) {
	var targets []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		require.Equal(t, http.MethodPut, req.Method)
		require.Equal(t, "/v1/nodes/"+recoveryNodeID+"/states/provision", req.URL.Path)
		var body map[string]any
		require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
		targets = append(targets, body["target"].(string))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	p := &ironicProvisioner{nodeID: recoveryNodeID, log: logr.Discard(), client: &gophercloud.ServiceClient{ProviderClient: &gophercloud.ProviderClient{HTTPClient: *server.Client()}, Endpoint: server.URL + "/v1/"}, cachedNode: &nodes.Node{UUID: recoveryNodeID, ProvisionState: string(nodes.DeployHold), InstanceInfo: map[string]any{mediaOwnershipVersion: float64(1)}}}
	result, err := p.Deprovision(t.Context(), false, metal3api.CleaningModeDisabled)
	require.NoError(t, err)
	require.Empty(t, result.ErrorMessage)
	require.Equal(t, []string{"abort"}, targets)
}

func TestHeldDeploymentRetriesInterruptedUnhold(t *testing.T) {
	var targets []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		require.Equal(t, http.MethodPut, req.Method)
		var body map[string]any
		require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
		targets = append(targets, body["target"].(string))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	p := &ironicProvisioner{nodeID: recoveryNodeID, log: logr.Discard(), client: &gophercloud.ServiceClient{ProviderClient: &gophercloud.ProviderClient{HTTPClient: *server.Client()}, Endpoint: server.URL + "/v1/"}, cachedNode: &nodes.Node{UUID: recoveryNodeID, ProvisionState: string(nodes.DeployWait), DeployStep: map[string]any{"interface": "deploy", "step": "hold"}, InstanceInfo: map[string]any{mediaOwnershipVersion: float64(1), mediaIdentityKey: mediaMap(recoveryIdentity())}, DriverInternalInfo: map[string]any{"ramdisk_virtual_media": map[string]any{"identity": mediaMap(recoveryIdentity())}}}}
	data := provisioner.ProvisionData{Image: metal3api.Image{URL: recoveryBoot, DiskFormat: ptrToLiveISO()}, DataImageURL: recoveryConfiguration, MediaID: recoveryMediaID, Media: recoveryIdentity()}
	result, err := p.Provision(t.Context(), data, false)
	require.NoError(t, err)
	require.Empty(t, result.ErrorMessage)
	require.Equal(t, []string{"unhold"}, targets)
	targets = nil
	p.cachedNode = &nodes.Node{UUID: recoveryNodeID, ProvisionState: string(nodes.DeployWait)}
	data.Media, data.MediaID, data.DataImageURL = nil, "", ""
	result, err = p.Provision(t.Context(), data, false)
	require.NoError(t, err)
	require.Equal(t, longRetryDelay, result.RequeueAfter)
	require.Empty(t, targets)
}
