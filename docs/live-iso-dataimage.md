# Live ISO with a configuration DataImage: MVP

This development change delivers an existing configuration ISO alongside a
shared live ISO before the first power-on. It uses the existing DataImage
resource and Ironic configdrive deployment request. No CRD fields are added.

## Scope

The MVP covers first boot, observation of the requested configuration media,
and ordinary deployment teardown. It requires matching BMO and Ironic changes,
Redfish virtual media, and separate compatible slots for the two images.

Database-loss recovery, publication journaling in Kubernetes, a publication
hold/acknowledgement protocol, and agentless hold/unhold continuation are
separate work. The existing recovery branches retain that implementation.
This branch does not qualify those scenarios or introduce a new guest callback
or seed-preparation protocol.

## Request

Create a DataImage with the same name and namespace as the BareMetalHost. Its
URL must refer to a prebuilt ISO with the label and layout expected by the
guest. Supply immutable image URLs for the duration of the deployment.

Request the deployment with this BareMetalHost annotation:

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

Set the annotation in the same update as the boot image and power request.
A missing or deleting DataImage prevents provisioning. BMO passes the existing
configuration image URL without rebuilding it as OpenStack metadata. Ironic
must confirm both images are mounted before powering on the host. Missing
capacity or an attachment failure stops the deployment before power-on.

The request is explicit so existing live ISO consumers keep their behavior.
A DataImage alone does not opt an existing consumer into the deployment path.
Use the matching development Ironic image; the request flag is not capability
negotiation with older versions. The Ironic image must include the existing
``file`` utility used by its configuration-drive MIME detection.

## Status and normal teardown

The deployment owns its configuration image until normal teardown succeeds.
BMO records the DataImage identity on the host and the DataImage, protects it
with the existing finalizer, and keeps normal power-management attachment
logic separate from this deployment. This prevents a configuration update or
delete from ejecting media while the live guest is using it.

DataImage status reports the claimed source URL only after Ironic observes
its exact publication attached. Configdrive source URLs remain redacted by
the Ironic API; URL fingerprints provide the observation identity. These
fingerprints identify URLs, not the bytes served by mutable sources.

Power off and clear the live ISO request to deprovision normally. Ironic
releases the deployment media and BMO acknowledges DataImage release before
removing ownership. Delete the released DataImage before requesting another
deployment. A DataImage deletion by itself waits for deployment teardown.
Do not edit controller-owned ownership annotations to bypass this sequence.

## Validation boundary

Unit tests cover forwarding the original ISO, failure before power-on,
attachment identity, normal cleanup, immutable deployment input, and
isolation from ordinary DataImage handling. Existing disk and unannotated
live ISO paths retain their behavior.

Fresh end-to-end testing on the reset OpenShift 5.0.7 hub is pending. It must
cover the inspected-host handoff, first cold boot with both media, DataImage
status, normal teardown, and an ordinary provisioning regression.
