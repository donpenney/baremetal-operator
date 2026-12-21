package ironic

import (
	"errors"

	"github.com/metal3-io/baremetal-operator/pkg/provisioner"
)

// validateProvisionData provides early validation for provisioning data.
// The goal is to report errors as early as possible, before the node goes into
// cleaning and then deployment.
func validateProvisionData(data provisioner.ProvisionData) error {
	if data.MediaID != "" && (!data.Image.IsLiveISO() || data.DataImageURL == "" ||
		(data.CustomDeploy != nil && data.CustomDeploy.Method != "")) {
		return errors.New("durable media requires a live ISO and configuration URL without custom deployment")
	}
	if data.Image.URL != "" {
		if _, _, err := data.Image.GetChecksum(); err != nil {
			return err
		}
	}

	return nil
}
