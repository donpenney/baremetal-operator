# Live ISO boot with required configuration media

This development feature uses matching BMO and Ironic changes to attach a
configuration ISO before powering on a live ISO deployment. It requires
Redfish virtual-media boot and power interfaces with durable-media support,
with separate compatible slots for both images. Automated cleaning must be
disabled. It does not add fields to the Metal3 CRDs.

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

## Durable publication and recovery

BMO binds a deployment to its DataImage UID and requests media ownership
protocol version 1. Ironic publishes the boot and configuration images, then
enters its existing `deploy hold` state. This step does not insert media or
power on the server. BMO persists the returned publication fingerprints in the
controller-owned `baremetalhost.metal3.io/live-iso-media` annotation, bound to
the host's deployment claim. These fingerprints identify URLs, not ISO bytes;
the caller must supply immutable, verified sources. A successful write permits
BMO to acknowledge that identity in Ironic and request `unhold`.

At this publication hold, Ironic permits only the matching acknowledgement and
an irreversible teardown request to be updated. Other deployment inputs stay
protected. Because no provisioning agent is running, the conductor resumes
ramdisk deployment directly after `unhold`; it also accepts a retry interrupted
between its state transitions. Cancellation uses Ironic's `abort` operation and
runs teardown without resuming the pending boot step. Other held deployments
retain their existing API and heartbeat behavior.

The protocol uses prebuilt HTTP(S) sources and stable local HTTP(S)
publications. Ironic caches the boot ISO and rejects expiring Swift publication
URLs. Atomic file replacement preserves active readers during republication;
allow staging space if files cannot be hard-linked from cache. Teardown also
removes staging files left by an interrupted publication.

Ironic requires the acknowledged identity before inserting media or booting.
Its Redfish power interface checks the same identity before later power-on
and reboot requests. Power-off remains available if recovery or adoption
has failed. Removing request flags does not discard recorded ownership.

The journal exists before the first insertion, including a partially completed
insertion interrupted by a crash. After losing its database, Ironic can be
re-registered with the original node UUID and frozen boot/configuration input.
BMO restores the publication identity from the journal. For a running guest,
Ironic verifies the attached media and restores lost publications without
changing media, boot order or power. While off, it can restore a partially
completed insertion. Changed sources, publication URLs or unknown media state
fail closed instead of silently assuming ownership.

Shutdown does not depend on successful adoption. Teardown recovers from the
journal without downloading sources, ejects only matching publications and
confirms physical media release before BMO acknowledges DataImage release.
Unrelated media remains attached. The controller removes the publication
journal only after this verified teardown.

This is a matching-component development protocol, not capability negotiation
with an older Ironic. Prototype deployments created before publication
journaling cannot reconstruct lost ownership from their source URLs alone.
Their missing identity must not be inferred from whichever media occupies the
BMC slots. A new deployment must establish the journal before boot.

## Existing workflows

Without the request annotation or an existing deployment claim, live ISO
provisioning retains its previous behavior and does not read or forward a
DataImage. Ordinary disk provisioning and externally provisioned hosts continue
to use their existing paths. The presence of a DataImage alone does not opt
an existing consumer into the new ownership and status requirements.
