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
	"github.com/stretchr/testify/require"
	"testing"
)

func TestLiveISOMediaIdentityBindsDeploymentAndSources(t *testing.T) {
	const nodeID = "33ce8659-7400-4c68-9535-d10766f07a58"
	const mediaID = "dfc1dc07-cd2f-41fe-b41c-46cf5e74bf38"
	const boot = "https://images.example.com/shared/boot.iso"
	const config = "https://images.example.com/attempt/config.iso"
	original := LiveISOMedia{Version: 1, NodeID: nodeID, MediaID: mediaID, BootSourceSHA256: MediaURLSHA256(boot), ConfigurationSourceSHA256: MediaURLSHA256(config), BootMediaSHA256: MediaURLSHA256("published-boot.iso"), ConfigurationMediaSHA256: MediaURLSHA256("published-config.iso")}
	require.NoError(t, original.Validate(nodeID, mediaID, boot, config))
	for _, tc := range []struct {
		name   string
		mutate func(*LiveISOMedia)
	}{
		{"different node", func(m *LiveISOMedia) { m.NodeID = "c832020f-089b-485a-9f67-e52f3ca76324" }},
		{"different deployment", func(m *LiveISOMedia) { m.MediaID = "c832020f-089b-485a-9f67-e52f3ca76324" }},
		{"unsupported protocol", func(m *LiveISOMedia) { m.Version = 2 }},
		{"boot source changed", func(m *LiveISOMedia) { m.BootSourceSHA256 = MediaURLSHA256("replacement.iso") }},
		{"configuration source changed", func(m *LiveISOMedia) { m.ConfigurationSourceSHA256 = MediaURLSHA256("other-attempt.iso") }},
		{"malformed publication hash", func(m *LiveISOMedia) { m.ConfigurationMediaSHA256 = "not-a-hash" }},
		{"same publication for both roles", func(m *LiveISOMedia) { m.ConfigurationMediaSHA256 = m.BootMediaSHA256 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := original
			tc.mutate(&changed)
			require.Error(t, changed.Validate(nodeID, mediaID, boot, config))
		})
	}
}
