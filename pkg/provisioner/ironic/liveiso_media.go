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
	"context"
	"encoding/json"
	"fmt"

	"github.com/gophercloud/gophercloud/v2/openstack/baremetal/v1/nodes"
	"github.com/metal3-io/baremetal-operator/pkg/provisioner"
	"github.com/metal3-io/baremetal-operator/pkg/provisioner/ironic/clients"
)

const mediaOwnershipVersion = "ramdisk_media_ownership_version"
const mediaIdentityKey = "ramdisk_media_identity"

func mediaMap(media *provisioner.LiveISOMedia) any {
	if media == nil {
		return nil
	}
	return map[string]any{
		"version": float64(media.Version), "node_uuid": media.NodeID, "media_id": media.MediaID,
		"boot_source_sha256":          media.BootSourceSHA256,
		"configuration_source_sha256": media.ConfigurationSourceSHA256,
		"boot_media_sha256":           media.BootMediaSHA256,
		"configuration_media_sha256":  media.ConfigurationMediaSHA256,
	}
}

func decodeMedia(raw any) (*provisioner.LiveISOMedia, error) {
	encoded, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var media provisioner.LiveISOMedia
	if err := json.Unmarshal(encoded, &media); err != nil {
		return nil, err
	}
	return &media, nil
}

func liveISORecoveryInfo(data *provisioner.LiveISORecovery) map[string]any {
	info := map[string]any{
		"boot_iso":                            data.BootURL,
		"configdrive":                         data.ConfigurationURL,
		"ramdisk_configuration_required":      true,
		"ramdisk_configuration_source_sha256": provisioner.MediaURLSHA256(data.ConfigurationURL),
	}
	if data.Protocol == 1 {
		info[mediaOwnershipVersion] = float64(1)
		info["ramdisk_media_id"] = data.MediaID
		info["ramdisk_media_cleanup"] = data.Cleanup
		info[mediaIdentityKey] = mediaMap(data.Media)
	}
	return info
}

func (p *ironicProvisioner) restoreLiveISOInfo(updater *clients.NodeUpdater, node *nodes.Node, data provisioner.ManagementAccessData) error {
	recovery := data.LiveISO
	if recovery == nil {
		// Teardown was independently verified before the controller removed
		// its claim. Clear settings restored during recovery before ordinary
		// externally-provisioned power/DataImage handling resumes.
		if nodes.ProvisionState(node.ProvisionState) == nodes.Available && node.InstanceInfo["ramdisk_media_cleanup"] == true {
			updater.SetInstanceInfoOpts(clients.UpdateOptsData{
				"boot_iso": nil, "configdrive": nil,
				"ramdisk_configuration_required":      nil,
				"ramdisk_configuration_source_sha256": nil,
				mediaOwnershipVersion:                 nil, mediaIdentityKey: nil,
				"ramdisk_media_id": nil, "ramdisk_media_cleanup": nil,
			}, node)
		}
		return nil
	}
	if recovery.Media != nil {
		if err := recovery.Media.Validate(node.UUID, recovery.MediaID, recovery.BootURL, recovery.ConfigurationURL); err != nil {
			return err
		}
	}
	info := liveISORecoveryInfo(recovery)
	// Ironic masks configdrive URLs. Compare a non-secret source fingerprint
	// rather than generating the same PATCH forever against a masked value.
	if node.InstanceInfo["ramdisk_configuration_source_sha256"] == info["ramdisk_configuration_source_sha256"] && node.InstanceInfo["configdrive"] != nil && node.InstanceInfo["configdrive"] != "" {
		delete(info, "configdrive")
	}
	info["capabilities"] = buildInstanceInfoCapabilities(data.BootMode)
	updater.SetInstanceInfoOpts(info, node)
	updater.SetTopLevelOpt("deploy_interface", "ramdisk", node.DeployInterface)
	updater.SetTopLevelOpt("instance_uuid", string(p.objectMeta.UID), node.InstanceUUID)
	return nil
}

func durableMediaRequested(node *nodes.Node) bool {
	value := node.InstanceInfo[mediaOwnershipVersion]
	if value == 1 || value == float64(1) || node.InstanceInfo[mediaIdentityKey] != nil {
		return true
	}
	record, _ := node.DriverInternalInfo["ramdisk_virtual_media"].(map[string]any)
	return record["identity"] != nil
}

func (p *ironicProvisioner) acknowledgeLiveISOMedia(ctx context.Context, node *nodes.Node, data provisioner.ProvisionData) (provisioner.Result, error) {
	if !data.Image.IsLiveISO() || data.DataImageURL == "" || data.MediaID == "" || !durableMediaRequested(node) || node.DeployStep["step"] != "hold" {
		return operationFailed("unexpected held deployment; refusing to resume it")
	}
	record, ok := node.DriverInternalInfo["ramdisk_virtual_media"].(map[string]any)
	if !ok {
		return operationFailed("held live ISO deployment has no publication plan")
	}
	planned, err := decodeMedia(record["identity"])
	if err != nil {
		return transientError(err)
	}
	if err := planned.Validate(node.UUID, data.MediaID, data.Image.URL, data.DataImageURL); err != nil {
		return transientError(err)
	}
	if data.Media == nil {
		return provisioner.Result{Dirty: true, RequeueAfter: shortRetryDelay, Media: planned}, nil
	}
	if *data.Media != *planned {
		return operationFailed("held live ISO publications do not match the durable ownership record")
	}
	updater := clients.UpdateOptsBuilder(p.log)
	updater.SetInstanceInfoOpts(clients.UpdateOptsData{mediaIdentityKey: mediaMap(data.Media)}, node)
	updated, success, result, err := p.tryUpdateNode(ctx, node, updater)
	if !success {
		return result, err
	}
	return p.changeNodeProvisionState(ctx, updated, nodes.ProvisionStateOpts{Target: nodes.TargetUnhold})
}

// mediaReleased independently verifies teardown rather than treating a new or
// empty Ironic record as proof that its predecessor's physical media disappeared.
func (p *ironicProvisioner) mediaReleased(ctx context.Context, node *nodes.Node) (bool, error) {
	if node.PowerState != powerOff {
		return false, fmt.Errorf("live ISO media release requires confirmed power-off")
	}
	raw := node.InstanceInfo[mediaIdentityKey]
	var media *provisioner.LiveISOMedia
	if raw != nil {
		var err error
		media, err = decodeMedia(raw)
		if err != nil {
			return false, err
		}
		mediaID, _ := node.InstanceInfo["ramdisk_media_id"].(string)
		if err := media.ValidateIdentity(node.UUID, mediaID); err != nil {
			return false, err
		}
		boot, _ := node.InstanceInfo["boot_iso"].(string)
		sourceHash, _ := node.InstanceInfo["ramdisk_configuration_source_sha256"].(string)
		if media.Version != 1 || media.NodeID != node.UUID || media.BootSourceSHA256 != provisioner.MediaURLSHA256(boot) || media.ConfigurationSourceSHA256 != sourceHash {
			return false, fmt.Errorf("cannot verify released live ISO media identity")
		}
	}
	if !p.availableFeatures.HasVirtualMediaGetAPI() {
		return false, fmt.Errorf("live ISO media release requires API version 1.93")
	}
	response := nodes.GetVirtualMedia(ctx, p.client, node.UUID)
	if response.Err != nil {
		return false, response.Err
	}
	var devices []struct {
		Image    string `json:"image"`
		Inserted *bool  `json:"inserted"`
	}
	if err := response.ExtractInto(&devices); err != nil {
		return false, err
	}
	if len(devices) == 0 {
		return false, fmt.Errorf("virtual media release could not be observed")
	}
	for _, device := range devices {
		if device.Inserted == nil || (*device.Inserted && device.Image == "") {
			return false, fmt.Errorf("virtual media state is unknown")
		}
		if !*device.Inserted {
			continue
		}
		if media == nil {
			return false, fmt.Errorf("inserted virtual media has no durable ownership record")
		}
		hash := provisioner.MediaURLSHA256(device.Image)
		if hash == media.BootMediaSHA256 || hash == media.ConfigurationMediaSHA256 {
			return false, nil
		}
	}
	return true, nil
}
