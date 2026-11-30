# Live ISO boot with required configuration media

This development feature uses matching BMO and Ironic changes to attach a
configuration ISO before powering on a live ISO deployment. It requires a
Redfish virtual-media boot interface and hardware with separate compatible
slots for both images. It does not add fields to the Metal3 CRDs.

## Explicit request

Create a DataImage with the same name and namespace as the BareMetalHost.
Then request the deployment with this BareMetalHost annotation:

```yaml
metadata:
  annotations:
    baremetalhost.metal3.io/require-live-iso-dataimage: "true"
spec:
  image:
    url: https://images.example.com/boot.iso
    format: live-iso
  online: true
```

Set the request annotation in the same update as the boot image and power
request. A missing, deleting or unreadable DataImage prevents provisioning.
Its configuration ISO must already use the label and layout expected by the
guest. BMO forwards the URL without rebuilding OpenStack metadata.

BMO sets `instance_info.ramdisk_configuration_required=true` in Ironic. Ironic
validates the boot interface, preserves occupied media slots and confirms
both images are inserted before power-on. An incompatible boot interface or
insufficient media capacity fails rather than booting without configuration.
Use the matching development components; this request is not capability
negotiation with an older Ironic.

## Ownership and teardown

BMO records controller-owned deployment identity in
`baremetalhost.metal3.io/live-iso-dataimage` on the host and
`dataimage.metal3.io/deployment-owner` on the DataImage. Configuration inputs
are immutable for that deployment. Removing the request annotation does not
release existing ownership or make configuration optional.

Power off the host and clear its live ISO request to deprovision. BMO releases
the DataImage only after provisioner teardown succeeds. Delete the released
DataImage before requesting another deployment. Preserve the controller-owned
annotations until BMO cleans them up; do not edit them to bypass cleanup.

## Existing workflows

Without the request annotation or an existing deployment claim, live ISO
provisioning retains its previous behavior and does not read or forward a
DataImage. Ordinary disk provisioning and externally provisioned hosts continue
to use their existing paths. The presence of a DataImage alone does not opt
an existing consumer into the new ownership and status requirements.
