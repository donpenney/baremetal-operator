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

package provisioner

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/google/uuid"
)

// LiveISOMedia is the non-secret publication identity persisted before media
// insertion or boot. Sources and publications are bound separately because
// Ironic publishes cached copies rather than attaching the source URLs.
type LiveISOMedia struct {
	Version                   int    `json:"version"`
	NodeID                    string `json:"node_uuid"`
	MediaID                   string `json:"media_id"`
	BootSourceSHA256          string `json:"boot_source_sha256"`
	ConfigurationSourceSHA256 string `json:"configuration_source_sha256"`
	BootMediaSHA256           string `json:"boot_media_sha256"`
	ConfigurationMediaSHA256  string `json:"configuration_media_sha256"`
}

func MediaURLSHA256(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func (m LiveISOMedia) ValidateIdentity(nodeID, mediaID string) error {
	if m.Version != 1 || m.NodeID != nodeID || m.MediaID != mediaID {
		return fmt.Errorf("live ISO media belongs to another node or deployment")
	}
	if _, err := uuid.Parse(m.NodeID); err != nil {
		return fmt.Errorf("invalid live ISO media node UUID: %w", err)
	}
	if _, err := uuid.Parse(m.MediaID); err != nil {
		return fmt.Errorf("invalid live ISO media deployment UUID: %w", err)
	}
	for _, digest := range []string{m.BootSourceSHA256, m.ConfigurationSourceSHA256, m.BootMediaSHA256, m.ConfigurationMediaSHA256} {
		decoded, err := hex.DecodeString(digest)
		if err != nil || len(decoded) != sha256.Size || digest != hex.EncodeToString(decoded) {
			return fmt.Errorf("invalid live ISO media fingerprint")
		}
	}
	if m.BootMediaSHA256 == m.ConfigurationMediaSHA256 {
		return fmt.Errorf("live ISO boot and configuration publications must differ")
	}
	return nil
}

func (m LiveISOMedia) Validate(nodeID, mediaID, bootURL, configurationURL string) error {
	if err := m.ValidateIdentity(nodeID, mediaID); err != nil {
		return err
	}
	if m.BootSourceSHA256 != MediaURLSHA256(bootURL) || m.ConfigurationSourceSHA256 != MediaURLSHA256(configurationURL) {
		return fmt.Errorf("live ISO media source identity changed")
	}
	return nil
}

// LiveISORecovery contains validated Kubernetes-owned input for re-registration.
// Media remains nil until the controller has durably saved the publication plan.
type LiveISORecovery struct {
	BootURL          string
	ConfigurationURL string
	MediaID          string
	Protocol         int
	Cleanup          bool
	Media            *LiveISOMedia
}
