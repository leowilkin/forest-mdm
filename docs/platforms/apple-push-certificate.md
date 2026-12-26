---
title: Set up an Apple push certificate
description: Get the certificate Forest needs to reach Apple devices, install it, and renew it every year.
sidebar:
  order: 4
  label: Apple push certificate
---

Forest needs an MDM push certificate from Apple before it can manage any Apple
device. You do this once, then renew it every year.

You need:

- the administrator role in Forest and an HTTPS server address;
- an Apple Account your organization can keep, not one that leaves with a
  person;
- a vendor who signs your request. This is either an MDM vendor you work with
  or the community service in step 2.

:::danger[Always renew with the same Apple Account]
Renew the original certificate to keep its MDM topic. Forest rejects a
replacement whose topic differs from the active certificate.
Write down which account you used.
:::

## Get the certificate

1. **Create the request.** Open **Setup**, "Set up Apple devices", "Get and
   install a push certificate". Select **Generate a new key and request**, then
   **Download the CSR** (`forest.csr`), or copy "Certificate signing request
   (PEM)". Forest keeps the private key, encrypted.

   Generate only once. Doing it again replaces the key and makes the previous
   request useless.

2. **Have it signed by a vendor.** Send `forest.csr` to your MDM vendor. Legally
   recognized organizations that use open source MDM can instead use
   the independent signing service linked in the Apple setup guide:

   1. Read its terms, and sign in with GitHub or GitLab.
   2. Open **Sign**. Upload `forest.csr`, or paste the request under "Or paste
      PEM text".
   3. Download the signed request bundle.

   Forest sends nothing to this service. Share only the request, never a private
   key.

3. **Get the certificate from Apple.** Open the
   Apple Push Certificates Portal using the link in the setup guide and sign
   in with your organization's Apple Account. Choose **Create a Certificate**,
   accept the terms, upload the signed bundle and download the PEM certificate.

4. **Install it in Forest.** Back in the same setup step, choose the file under
   "Apple MDM push certificate (PEM)". Leave "Matching private key (unencrypted
   PEM)" blank if you created the request in Forest. Select **Check and install
   certificate**.

If you already have an MDM push certificate and its private key, skip to step 4
and choose both files.

## Check that it worked

"Check the push certificate" shows the topic and the expiry date, and the step
is done. These checks happen on your server only. To test Apple's push service,
enroll a device and send **Refresh inventory**.

## Renew it every year

The setup guide warns you from 30 days before the certificate expires. When it
expires, Forest can no longer wake devices.

1. Select **Generate a new key and request**, and have the new request signed as
   above.
2. In Apple's portal, sign in with the **same Apple Account** and choose
   **Renew** next to the original certificate. Do not create a new one.
3. Upload the signed bundle, download the certificate and install it in Forest.

Enrolled devices keep working and need no action.

## If something goes wrong

| Message | What to do |
| --- | --- |
| "choose the matching private key or generate a request in Forest first" | Forest has no request waiting for a certificate. Choose the certificate's private key too, or start again at step 1. |
| "choose a PEM certificate and its matching private key" | The file is not a PEM certificate, for example because you chose the vendor's signed bundle, or it does not match the key. If you generated a second request, have that one signed. |
| "download an MDM push certificate from the Apple Push Certificates Portal" | You chose another kind of certificate. Choose the file from Apple's portal. |
| "check the server clock and upload a current certificate" | The certificate has expired or is not valid yet. Check the server's time, then renew. |
| "the topic changed. Renew the existing certificate with the same Apple Account" | You created a new certificate. In Apple's portal, renew the original instead. |

## Through the API

`apple.status` shows the state. `apple.csr.generate`, `apple.csr.download` and
`apple.push_cert.upload` do the steps above and need the administrator role. See
[Operations](../api/operations.md).

## Next steps

- [Enroll a Mac](macos.md)
- [Enroll an iPhone or iPad](iphone-and-ipad.md)
