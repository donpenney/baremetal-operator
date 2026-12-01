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
	"encoding/json"
	"fmt"

	metal3api "github.com/metal3-io/baremetal-operator/apis/metal3.io/v1alpha1"
	"github.com/metal3-io/baremetal-operator/pkg/provisioner"
)

const liveISOMediaAnnotation = "baremetalhost.metal3.io/live-iso-media"

type liveISOMediaRecord struct {
	ClaimSHA256 string                   `json:"claimSHA256"`
	Media       provisioner.LiveISOMedia `json:"media"`
}

func claimFingerprint(claim *liveISODataImageClaim) (string, error) {
	data, err := json.Marshal(claim)
	if err != nil {
		return "", err
	}
	// Sort wire keys independently of Go struct field order. RawMessage keeps
	// the generation integer exact while making the persisted binding stable.
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &fields); err != nil {
		return "", err
	}
	data, err = json.Marshal(fields)
	if err != nil {
		return "", err
	}
	return provisioner.MediaURLSHA256(string(data)), nil
}

func readLiveISOMedia(host *metal3api.BareMetalHost, claim *liveISODataImageClaim) (*provisioner.LiveISOMedia, error) {
	raw, present := host.Annotations[liveISOMediaAnnotation]
	if !present {
		return nil, nil
	}
	if claim == nil {
		return nil, fmt.Errorf("live ISO media has no deployment claim")
	}
	var record liveISOMediaRecord
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		return nil, fmt.Errorf("invalid live ISO media record: %w", err)
	}
	fingerprint, err := claimFingerprint(claim)
	if err != nil {
		return nil, err
	}
	if record.ClaimSHA256 != fingerprint {
		return nil, fmt.Errorf("live ISO media deployment identity changed")
	}
	if err := record.Media.Validate(host.Status.Provisioning.ID, string(claim.UID), claim.BootURL, claim.URL); err != nil {
		return nil, err
	}
	return &record.Media, nil
}

func writeLiveISOMedia(host *metal3api.BareMetalHost, media *provisioner.LiveISOMedia) (bool, error) {
	claim, err := readLiveISODataImage(host)
	if err != nil {
		return false, err
	}
	if claim == nil || claim.MediaProtocol != 1 {
		return false, fmt.Errorf("live ISO publication plan has no durable-protocol deployment claim")
	}
	if err := media.Validate(host.Status.Provisioning.ID, string(claim.UID), claim.BootURL, claim.URL); err != nil {
		return false, err
	}
	previous, err := readLiveISOMedia(host, claim)
	if err != nil {
		return false, err
	}
	if previous != nil {
		if *previous != *media {
			return false, fmt.Errorf("live ISO publication identity changed; deployment must be stopped")
		}
		return false, nil
	}
	fingerprint, err := claimFingerprint(claim)
	if err != nil {
		return false, err
	}
	raw, err := json.Marshal(liveISOMediaRecord{ClaimSHA256: fingerprint, Media: *media})
	if err != nil {
		return false, err
	}
	host.Annotations[liveISOMediaAnnotation] = string(raw)
	return true, nil
}

func liveISORecovery(host *metal3api.BareMetalHost) (*provisioner.LiveISORecovery, error) {
	claim, err := readLiveISODataImage(host)
	if err != nil {
		return nil, err
	}
	if claim == nil {
		if _, present := host.Annotations[liveISOMediaAnnotation]; present {
			return nil, fmt.Errorf("live ISO media has no deployment claim")
		}
		return nil, nil
	}
	media, err := readLiveISOMedia(host, claim)
	if err != nil {
		return nil, err
	}
	return &provisioner.LiveISORecovery{
		BootURL: claim.BootURL, ConfigurationURL: claim.URL, MediaID: string(claim.UID), Protocol: claim.MediaProtocol, Media: media,
		Cleanup: !host.DeletionTimestamp.IsZero() || host.Status.Provisioning.State == metal3api.StateDeprovisioning || host.Spec.Image == nil,
	}, nil
}
