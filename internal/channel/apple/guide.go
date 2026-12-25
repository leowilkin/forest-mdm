package apple

import (
	"context"
	"fmt"
	"net/url"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
)

const installDeadline = "Finish installing within 30 minutes of downloading the profile. After that, installation fails and you may see a SCEP certificate error. Download a fresh copy and try again."

func done(ok bool) string {
	if ok {
		return app.StepDone
	}
	return ""
}

func (c *channel) Guide(ctx context.Context) (*app.Guide, error) {
	s, err := c.status(ctx, op.Empty{})
	if err != nil {
		return nil, err
	}
	var count int
	if err = c.a.Store.QueryRow(ctx, "SELECT COUNT(*) FROM device_channels WHERE channel = ?", ID).Scan(&count); err != nil {
		return nil, err
	}
	request := []app.Block{
		app.Text("Apple Push Notification service (APNs) wakes devices. Commands and inventory travel directly between the device and Forest. If you already have an MDM push certificate and its PEM private key, skip to the upload form below."),
		app.Text("For a new certificate or renewal, generate a certificate signing request (CSR). Forest keeps the private key encrypted. Generating again replaces the pending key and invalidates your previous request."),
		app.FormBlock(app.Form{Operation: "apple.csr.generate", Method: "POST", Path: "/api/v1/apple/csr", Submit: "Generate a new key and request", Fields: []app.Field{}}),
	}
	if s.CSRReady && op.ActorFrom(ctx).Role.Allows(op.Admin) {
		csr, err := c.download(ctx, op.Empty{})
		if err != nil {
			return nil, err
		}
		request = append(request, app.Copy("Certificate signing request (PEM)", string(csr.Data)))
		request = append(request, app.Download("Download the CSR", "/api/v1/apple/csr", "forest.csr"))
	}
	request = append(request,
		app.Text("Ask your MDM vendor to sign forest.csr for Apple. Legally recognized organizations using open source MDM can also use the independent mdmcert.download service. Review its terms, sign in with GitHub or GitLab, open Sign, choose “Or paste PEM text” and paste the copied request, or upload forest.csr. Download the signed request bundle. Forest sends nothing to this site. Share only the CSR, never your private key."),
		app.Link("Open the community signing service", "https://mdmcert.download/"),
		app.Text("Sign in to Apple with an Apple Account your organization can keep. Record which account you use. For the first certificate choose Create a Certificate and accept the terms. Upload the vendor-signed bundle and download the resulting PEM certificate."),
		app.Note("warning", "Renew every year before expiry. Use the same Apple Account and choose Renew next to the original certificate. Upload a fresh vendor-signed request there. Creating another certificate changes the topic and would require devices to enroll again."),
		app.Link("Open Apple Push Certificates Portal", "https://identity.apple.com/pushcert"),
		app.FormBlock(app.Form{Operation: "apple.push_cert.upload", Method: "POST", Path: "/api/v1/apple/push-certificate", Submit: "Check and install certificate", Fields: []app.Field{
			{Name: "certificate", Label: "Apple MDM push certificate (PEM)", Type: "file", Required: true},
			{Name: "key", Label: "Matching private key (unencrypted PEM)", Type: "file", Help: "Leave blank if you generated the request here."},
		}}))
	detail := "Upload the certificate above."
	if s.Topic != "" {
		detail = fmt.Sprintf("Topic %s. Expires %s UTC.", s.Topic, s.Expires.UTC().Format("2006-01-02 15:04"))
	}
	checks := []app.Block{app.Status("MDM topic, matching key and dates", s.Valid, detail), app.Copy("Device CA fingerprint (SHA-256)", s.CAFingerprint), app.Text("These checks are local. Send a refresh command after enrollment to test delivery through APNs.")}
	if s.RenewSoon {
		checks = append(checks, app.Note("warning", "Renew now with the same Apple Account. Push stops when the certificate expires."))
	}
	g := &app.Guide{ID: ID, Title: "Set up Apple devices", Summary: "Manage Apple devices through their built-in management client.", Platforms: c.Info().Platforms, Steps: []app.Step{
		{ID: "address", Title: "Set a permanent HTTPS address", State: done(s.HTTPS), Blocks: []app.Block{
			app.Status("HTTPS address configured", s.HTTPS, c.a.PublicURL(ctx)),
			app.Text("Set the public address in the Forest setup guide. Use a certificate the devices trust. Forward /mdm/apple/ including PUT requests and the Mdm-Signature header unchanged. Allow outbound HTTPS to APNs and let devices reach Apple push services.")}},
		{ID: "certificate", Title: "Get and install a push certificate", State: done(s.Valid), Blocks: request},
		{ID: "verify", Title: "Check the push certificate", State: done(s.Valid), Blocks: checks},
		{ID: "enroll", Title: "Enroll a first device", State: done(count > 0), Blocks: []app.Block{
			app.Text("Under Enrollment, create a limited-use enrollment link. Keep the link private because it authorizes a new device identity. Open it in Safari on the device and choose Apple management."),
			app.Note("warning", installDeadline),
			app.Text("Check Devices for inventory. Before reinstalling, remove management while the device is online and wait for check-out. If the device cannot check out, for example after an erase, an administrator must verify the device and remove the old record first. A fresh profile cannot take over a linked device."),
			app.Status("Apple devices enrolled", count > 0, fmt.Sprint(count)), app.Wait("Waiting for an Apple device")}},
	}}
	return g.Finish(), nil
}

func (c *channel) Enrollment(ctx context.Context, t *core.EnrollmentToken) ([]app.EnrollmentMethod, error) {
	if !c.Ready(ctx) || !t.Usable() {
		return nil, nil
	}
	link := app.Download("Download enrollment profile", c.a.PublicURL(ctx)+"/mdm/apple/enroll/forest.mobileconfig?token="+url.QueryEscape(t.Secret), "forest.mobileconfig")
	warning := app.Note("warning", "Install only from your organization’s trusted Forest address. The profile is unsigned. Management allows inventory, configuration, remote lock and erase. Download a fresh copy for each device. "+installDeadline)
	return []app.EnrollmentMethod{
		{ID: "apple-macos", Channel: ID, Platforms: []core.Platform{core.MacOS}, Title: "Apple management for Mac", Blocks: []app.Block{warning, link,
			app.Text("Open forest.mobileconfig in Downloads. Go to System Settings → General → Device Management. Under Downloaded, double-click the Forest profile. Review the permissions, click Continue and then Install or Enroll. Enter an administrator password if asked. Check that the profile appears under Device Management.")}},
		{ID: "apple-mobile", Channel: ID, Platforms: []core.Platform{core.IOS, core.IPadOS}, Title: "Apple management for iPhone and iPad", Blocks: []app.Block{warning, link,
			app.Text("Use Safari and tap Allow when asked to download the profile. Within eight minutes open Settings and tap Profile Downloaded or Enroll in your organization. You can also open General → VPN & Device Management. Tap the Forest profile, tap Install, enter your passcode, review the management warning and confirm Install and Trust if prompted. Tap Done. If Stolen Device Protection blocks installation, try again at a familiar location.")}},
	}, nil
}
