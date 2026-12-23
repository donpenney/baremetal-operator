# Prebuilt configuration images

The Secret referenced by `BareMetalHost.spec.userData` can supply a complete,
prebuilt configuration image instead of inline first-boot configuration:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: host-configuration
  namespace: inventory
type: Opaque
stringData:
  configDriveURL: https://images.example.com/configuration.iso
```

Reference it through the existing `spec.userData.name` field. The Secret must
be in the host namespace. Its `configDriveURL` must be an absolute HTTP or HTTPS
URL without a fragment. The key is an explicit alternative to `userData` and
`value`; providing both modes is rejected. Explicit `spec.metaData` and
`spec.networkData` references are also rejected because this mode supplies the
entire configdrive. `spec.preprovisioningNetworkDataName` remains available for
inspection networking.

BMO forwards the URL as Ironic's top-level configdrive, not as text embedded in
`user_data`. Ironic fetches the image and preserves its contents. The publisher
must provide the filesystem label and layout understood by the guest. Keep the
URL and image contents unchanged for the deployment's lifetime.

This input is supported for disk provisioning and live ISO deployments. A live
ISO requires hardware and an Ironic boot interface capable of mounting both
images concurrently. The prototype has been demonstrated on Dell XR8620t
hardware; other platforms require validation. Ordinary live ISO requests without
the URL retain their existing behavior. DataImage remains an independent API
and is not used to supply deployment configuration through this mechanism.
