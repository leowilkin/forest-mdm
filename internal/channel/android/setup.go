package android

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"

	"google.golang.org/api/androidmanagement/v1"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

// EnterpriseRef names an Android Enterprise in the Google Cloud project.
type EnterpriseRef struct {
	Name        string `json:"name" jsonschema:"Google's identifier, e.g. enterprises/LC0123abcd"`
	DisplayName string `json:"display_name,omitempty"`
}

// Status is what android.status returns.
type Status struct {
	Ready          bool   `json:"ready" jsonschema:"true when a key is uploaded and an enterprise is connected, so devices can enroll"`
	ProjectID      string `json:"project_id,omitempty" jsonschema:"the Google Cloud project the uploaded key belongs to"`
	ServiceAccount string `json:"service_account,omitempty" jsonschema:"address of the service account Forest signs in to Google as"`
	KeyWorks       *bool  `json:"key_works" jsonschema:"result of a live call to Google with the key; null when no key is uploaded"`
	KeyProblem     string `json:"key_problem,omitempty" jsonschema:"what to fix when key_works is false"`
	Enterprise     string `json:"enterprise,omitempty" jsonschema:"the connected Android Enterprise, e.g. enterprises/LC0123abcd"`
	EnterpriseName string `json:"enterprise_display_name,omitempty"`
	// AvailableEnterprises is filled while no enterprise is connected.
	AvailableEnterprises []EnterpriseRef `json:"available_enterprises" jsonschema:"enterprises that already exist in the project and can be connected with android.enterprise.adopt"`
	SignupPending        bool            `json:"signup_pending" jsonschema:"a signup link was created and Google has not sent the administrator back yet"`
	Devices              int             `json:"devices" jsonschema:"devices currently managed through this channel"`
	LastSyncAt           core.Time       `json:"last_sync_at" jsonschema:"when the device list was last read from Google"`
	LastSyncProblem      string          `json:"last_sync_problem,omitempty"`
	HeldDevices          []HeldDevice    `json:"held_devices" jsonschema:"devices in the enterprise that Forest neither enrolled nor removed, because its records cannot prove whether their enrollment link was valid when they enrolled; settle each with android.devices.accept or android.devices.remove"`
	CompanionPackage     string          `json:"companion_package,omitempty" jsonschema:"package of the Forest companion app that installs library APKs; empty until set with android.companion.set"`
}

// healthMemo remembers the last live check for a short while so that polling
// the setup guide does not call Google on every request.
type healthMemo struct {
	key         string
	at          time.Time
	err         *op.Error
	enterprises []EnterpriseRef
}

// check calls Google with the stored key: it reads the connected enterprise,
// or lists the project's enterprises when none is connected. That one call
// proves the key is valid, the API is enabled and the role is granted.
func (c *Channel) check(ctx context.Context) ([]EnterpriseRef, *op.Error) {
	raw := c.a.Setting(ctx, setKey)
	if raw == "" {
		return nil, op.Unavailable("no service account key has been uploaded")
	}
	ent := c.a.Setting(ctx, setEnterprise)
	memo := app.HashSecret(raw + "|" + ent)
	c.mu.Lock()
	h := c.health
	c.mu.Unlock()
	if h.key == memo && time.Since(h.at) < 30*time.Second {
		return h.enterprises, h.err
	}
	cl, err := c.client(ctx)
	if err != nil {
		return nil, explain(err, "")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	h = healthMemo{key: memo, at: time.Now()}
	if ent != "" {
		_, err = cl.svc.Enterprises.Get(ent).Context(ctx).Do()
	} else {
		h.enterprises, err = listEnterprises(ctx, cl)
	}
	h.err = explain(err, cl.project)
	c.mu.Lock()
	c.health = h
	c.mu.Unlock()
	return h.enterprises, h.err
}

func (c *Channel) forgetCheck() {
	c.mu.Lock()
	c.health = healthMemo{}
	c.mu.Unlock()
}

func listEnterprises(ctx context.Context, cl *client) ([]EnterpriseRef, error) {
	out := []EnterpriseRef{}
	err := cl.svc.Enterprises.List().ProjectId(cl.project).PageSize(100).Pages(ctx, func(r *androidmanagement.ListEnterprisesResponse) error {
		for _, e := range r.Enterprises {
			out = append(out, EnterpriseRef{Name: e.Name, DisplayName: e.EnterpriseDisplayName})
		}
		return nil
	})
	return out, err
}

func (c *Channel) status(ctx context.Context) Status {
	st := Status{Ready: c.Ready(ctx), ProjectID: c.a.Setting(ctx, setProject), ServiceAccount: c.a.Setting(ctx, setAccount),
		Enterprise: c.a.Setting(ctx, setEnterprise), EnterpriseName: c.a.Setting(ctx, setEnterpriseName),
		AvailableEnterprises: []EnterpriseRef{}}
	if c.a.Setting(ctx, setKey) != "" {
		ents, problem := c.check(ctx)
		ok := problem == nil
		st.KeyWorks = &ok
		if problem != nil {
			st.KeyProblem = problem.Message
		}
		if ents != nil {
			st.AvailableEnterprises = ents
		}
	}
	if _, err := c.pendingSignup(ctx); err == nil {
		st.SignupPending = true
	}
	_, st.Devices, _ = c.a.Store.Devices(ctx, store.DeviceFilter{Channel: ID, Limit: 1})
	if raw, err := c.a.Store.KVGet(ctx, bucketState, "last_sync"); err == nil {
		var ls lastSync
		_ = json.Unmarshal(raw, &ls)
		st.LastSyncAt, st.LastSyncProblem = ls.At, ls.Problem
	}
	st.HeldDevices = c.held(ctx)
	st.CompanionPackage = c.a.Setting(ctx, setCompanion)
	return st
}

// ---- operations ----

func (c *Channel) Operations(r *op.Registry) {
	op.Register(r, op.Meta{ID: "android.status", Method: "GET", Path: "/android/status", Tag: "android", Role: op.Viewer,
		Summary:     "Show how Android management is set up",
		Description: "Reports the Google Cloud project and service account in use, whether a live call to Google's Android Management API works with the uploaded key, which Android Enterprise is connected, and when devices were last read from Google. Start here when Android devices do not enroll or do not update."},
		func(ctx context.Context, _ op.Empty) (Status, error) { return c.status(ctx), nil })

	type companionIn struct {
		Package string `json:"package" jsonschema:"package name of the Forest companion app as published in managed Google Play, e.g. se.alphabeti.forest.companion; empty to stop using it"`
	}
	op.Register(r, op.Meta{ID: "android.companion.set", Method: "PUT", Path: "/android/companion", Tag: "android", Role: op.Admin,
		Summary:     "Set the companion app that installs library apps",
		Description: "Google installs only Google Play apps on Android Enterprise devices. APKs from Forest's app library reach them through the Forest companion app: publish it once as a private app in managed Google Play for your enterprise, then enter its package name here. Devices whose policies list library apps then get the companion app with Android's COMPANION_APP role, and it downloads each APK from Forest and installs it as a custom app. This works on fully managed devices only, not on work profiles. Empty stops using the companion: library apps are then reported as failed."},
		func(ctx context.Context, in companionIn) (Status, error) {
			pkg := strings.TrimSpace(in.Package)
			if pkg == "" {
				if err := c.a.Store.DeleteSetting(ctx, setCompanion); err != nil {
					return Status{}, err
				}
				return c.status(ctx), nil
			}
			if !packageName.MatchString(pkg) {
				return Status{}, op.Invalid("package", "this is not an Android package name; it looks like se.alphabeti.forest.companion")
			}
			if err := c.a.SetSetting(ctx, setCompanion, pkg, false); err != nil {
				return Status{}, err
			}
			return c.status(ctx), nil
		})

	type keyIn struct {
		Key string `json:"key" jsonschema:"the whole content of the service account key file (JSON) downloaded from Google Cloud"`
	}
	op.Register(r, op.Meta{ID: "android.key.upload", Method: "POST", Path: "/android/service-account", Tag: "android", Role: op.Admin,
		Summary:     "Upload the Google Cloud service account key",
		Description: "Forest manages Android devices by calling Google's Android Management API as a service account in your own Google Cloud project. This stores that account's JSON key, encrypted. Before saving, Forest calls Google with the key and refuses it if the key is invalid, the Android Management API is not enabled for the project, or the account lacks the Android Management User role, saying which. The key is never returned by any operation. Uploading again replaces the key; while an enterprise is connected the new key must belong to the same project."},
		func(ctx context.Context, in keyIn) (Status, error) {
			k, err := parseKey(in.Key)
			if err != nil {
				return Status{}, err
			}
			if ent, cur := c.a.Setting(ctx, setEnterprise), c.a.Setting(ctx, setProject); ent != "" && cur != "" && cur != k.ProjectID {
				return Status{}, op.Conflict("this key belongs to the project %s, but the connected Android Enterprise belongs to %s. Upload a key from %s, or disconnect the enterprise first", k.ProjectID, cur, cur)
			}
			cl, err := c.buildClient(k)
			if err != nil {
				return Status{}, op.Invalid("key", "the private key in this file cannot be read")
			}
			if _, err := listEnterprises(ctx, cl); err != nil {
				return Status{}, explain(err, k.ProjectID)
			}
			if err := c.a.SetSetting(ctx, setKey, strings.TrimSpace(in.Key), true); err != nil {
				return Status{}, err
			}
			_ = c.a.SetSetting(ctx, setProject, k.ProjectID, false)
			_ = c.a.SetSetting(ctx, setAccount, k.ClientEmail, false)
			c.forgetCheck()
			return c.status(ctx), nil
		})

	op.Register(r, op.Meta{ID: "android.key.delete", Method: "DELETE", Path: "/android/service-account", Tag: "android", Role: op.Admin, Destructive: true,
		Summary:     "Remove the Google Cloud service account key",
		Description: "Deletes the stored key from Forest. Only possible while no Android Enterprise is connected, because without the key Forest could no longer manage its devices. The key keeps working at Google until you delete it there (Google Cloud console, IAM & Admin, Service accounts, Keys)."},
		func(ctx context.Context, _ op.Empty) (op.Empty, error) {
			err := c.exclusive(ctx, waitInteractive, func(ctx context.Context, _ *lease) error {
				if c.a.Setting(ctx, setEnterprise) != "" {
					return op.Conflict("an Android Enterprise is still connected; disconnect it first")
				}
				for _, k := range []string{setKey, setProject, setAccount} {
					if err := c.a.Store.DeleteSetting(ctx, k); err != nil {
						return err
					}
				}
				_ = c.a.Store.KVDelete(ctx, bucketState, "signup")
				c.forgetCheck()
				return nil
			})
			return op.Empty{}, busyError(err)
		})

	type signupIn struct {
		DisplayName string `json:"display_name,omitempty" jsonschema:"organization name shown on managed devices; defaults to the organization name set in Forest"`
		AdminEmail  string `json:"admin_email,omitempty" jsonschema:"optional: prefills the Google account on Google's signup page"`
	}
	type signupOut struct {
		URL  string `json:"url" jsonschema:"open this in a browser and finish Google's signup; Google then sends the browser back to this server"`
		Note string `json:"note"`
	}
	op.Register(r, op.Meta{ID: "android.enterprise.signup", Method: "POST", Path: "/android/enterprise/signup", Tag: "android", Role: op.Admin,
		Summary:     "Start connecting an Android Enterprise",
		Description: "Asks Google for a signup link. Open the link, sign in with a Google account that is not already the administrator of another Android Enterprise (not already bound to an EMM) and follow Google's steps. Google then redirects the browser to this server, which finishes creating the enterprise; nothing else has to be called. If the browser cannot reach this server after signup, copy the enterpriseToken value from the address bar and pass it to android.enterprise.complete. The link is single use; calling this again makes a new one. Needs the server address to be set and a service account key to be uploaded."},
		func(ctx context.Context, in signupIn) (signupOut, error) {
			cl, err := c.client(ctx)
			if err != nil {
				return signupOut{}, err
			}
			if cl.enterprise != "" {
				return signupOut{}, op.Conflict("an Android Enterprise is already connected (%s). Disconnect it first to connect another", cl.enterprise)
			}
			base := c.a.PublicURL(ctx)
			if base == "" {
				return signupOut{}, op.Unavailable("set the server address first (Forest setup guide): Google sends the browser back to it after signup")
			}
			state := app.NewSecret(16)
			call := cl.svc.SignupUrls.Create().ProjectId(cl.project).CallbackUrl(signupCallbackURL(base, state))
			if in.AdminEmail != "" {
				call = call.AdminEmail(strings.TrimSpace(in.AdminEmail))
			}
			su, err := call.Context(ctx).Do()
			if err != nil {
				return signupOut{}, explain(err, cl.project)
			}
			p := signup{Name: su.Name, StateHash: app.HashSecret(state), DisplayName: firstNonEmpty(strings.TrimSpace(in.DisplayName), c.a.OrgName(ctx)), CreatedAt: core.Now()}
			raw, _ := json.Marshal(p)
			// Replacing the pending signup waits for a completion in flight.
			err = c.exclusive(ctx, waitInteractive, func(ctx context.Context, _ *lease) error {
				if ent := c.a.Setting(ctx, setEnterprise); ent != "" {
					return op.Conflict("an Android Enterprise is already connected (%s). Disconnect it first to connect another", ent)
				}
				return c.a.Store.KVSet(ctx, bucketState, "signup", raw)
			})
			if err != nil {
				return signupOut{}, busyError(err)
			}
			return signupOut{URL: su.Url, Note: "Open the link and finish Google's signup. The Android setup guide shows the enterprise as connected once Google has sent you back."}, nil
		})

	type completeIn struct {
		EnterpriseToken string `json:"enterprise_token" jsonschema:"the enterpriseToken value Google added to the address it redirected to after signup"`
	}
	op.Register(r, op.Meta{ID: "android.enterprise.complete", Method: "POST", Path: "/android/enterprise/complete", Tag: "android", Role: op.Admin,
		Summary:     "Finish connecting an Android Enterprise by hand",
		Description: "Normally not needed: Google redirects the browser back to this server after signup and the enterprise is created automatically. Use this only if that redirect did not arrive, with the enterpriseToken from the address Google redirected to. It must follow android.enterprise.signup."},
		func(ctx context.Context, in completeIn) (Status, error) {
			if strings.TrimSpace(in.EnterpriseToken) == "" {
				return Status{}, op.Invalid("enterprise_token", "paste the enterpriseToken value from the address Google redirected to")
			}
			if _, err := c.completeSignup(ctx, "", strings.TrimSpace(in.EnterpriseToken)); err != nil {
				return Status{}, err
			}
			return c.status(ctx), nil
		})

	type adoptIn struct {
		Name string `json:"name" jsonschema:"the enterprise to connect, e.g. enterprises/LC0123abcd, from available_enterprises in android.status"`
	}
	op.Register(r, op.Meta{ID: "android.enterprise.adopt", Method: "POST", Path: "/android/enterprise/adopt", Tag: "android", Role: op.Admin,
		Summary:     "Connect an Android Enterprise that already exists in the project",
		Description: "For moving or restoring a Forest server: if the Google Cloud project already has an Android Enterprise (android.status lists them as available_enterprises), connect to it instead of signing up again. Its devices appear in Forest at the next sync; they are not re-enrolled or erased. Connecting changes nothing on them: each device keeps the policy it has at Google, with its apps and restrictions, until you assign it a Forest policy. From then on Forest's generated policy REPLACES the old one for that device, and with Android's default app rules APPS THAT ARE NOT LISTED IN A FOREST POLICY ARE UNINSTALLED from a managed device (set restrictions.app_store to true in a policy to keep the whole Play Store available). Until a device has a Forest policy, its inventory is only as complete as its old policy's status reporting allows."},
		func(ctx context.Context, in adoptIn) (Status, error) {
			name := strings.TrimSpace(in.Name)
			if !strings.HasPrefix(name, "enterprises/") || strings.Count(name, "/") != 1 {
				return Status{}, op.Invalid("name", "must look like enterprises/LC0123abcd")
			}
			err := c.exclusive(ctx, waitInteractive, func(ctx context.Context, _ *lease) error {
				cl, err := c.client(ctx)
				if err != nil {
					return err
				}
				if cl.enterprise != "" {
					return op.Conflict("an Android Enterprise is already connected (%s)", cl.enterprise)
				}
				e, err := cl.svc.Enterprises.Get(name).Context(ctx).Do()
				if err != nil {
					return explain(err, cl.project)
				}
				// Devices already in the enterprise were enrolled by an earlier
				// server; this moment separates them from later enrollments.
				if err := c.a.SetSetting(ctx, setAdoptBefore, time.Now().UTC().Format(time.RFC3339), false); err != nil {
					return err
				}
				return c.bind(ctx, cl, e)
			})
			if err != nil {
				return Status{}, busyError(err)
			}
			return c.status(ctx), nil
		})

	type unbindIn struct {
		RemoveDevices    bool `json:"remove_devices,omitempty" query:"remove_devices" jsonschema:"also remove every device from the enterprise at Google first. This ERASES company-owned devices and deletes the work profile on personally owned devices"`
		DeleteEnterprise bool `json:"delete_enterprise,omitempty" query:"delete_enterprise" jsonschema:"also delete the enterprise itself at Google. Google then deletes every device in it as well, which ERASES company-owned devices and deletes work profiles, whatever remove_devices says"`
	}
	type unbindOut struct {
		DevicesRemoved  int    `json:"devices_removed" jsonschema:"devices Google was told to erase or remove the work profile from, one by one (remove_devices)"`
		DeletedAtGoogle bool   `json:"deleted_at_google" jsonschema:"whether Google deleted the enterprise itself; always false unless delete_enterprise was set"`
		Message         string `json:"message"`
	}
	op.Register(r, op.Meta{ID: "android.enterprise.unbind", Method: "DELETE", Path: "/android/enterprise", Tag: "android", Role: op.Admin, Destructive: true,
		Summary:     "Disconnect the Android Enterprise",
		Description: "Stops managing Android devices from this server. By default this only changes Forest: every Android device is marked unenrolled in Forest, the enrollment codes Forest made are deleted at Google, and the connection is forgotten. NOTHING IS REMOVED FROM ANY DEVICE AND THE ENTERPRISE IS NOT DELETED: the devices stay in the enterprise at Google and keep the last policy they received, and the enterprise can be connected again, here or on another Forest server, with android.enterprise.adopt. Two options go further, and neither can be undone. remove_devices=true first removes every device in the enterprise at Google, which FACTORY-RESETS EVERY COMPANY-OWNED DEVICE AND DELETES THE WORK PROFILE ON EVERY PERSONALLY OWNED DEVICE. delete_enterprise=true asks Google to PERMANENTLY DELETE THE ENTERPRISE AND, WITH IT, EVERY DEVICE IN IT, which Google documents as erasing or unenrolling all of them, even without remove_devices; Google only allows this for some enterprise types, and when it refuses, the response says so, the devices are untouched, and the organization has to be deleted by its owner at https://play.google.com/work (Admin Settings, Delete Organization)."},
		func(ctx context.Context, in unbindIn) (unbindOut, error) {
			out := unbindOut{}
			err := c.exclusive(ctx, waitInteractive, func(ctx context.Context, l *lease) error {
				cl, err := c.bound(ctx)
				if err != nil {
					return err
				}
				if in.RemoveDevices {
					devs, err := listDevices(ctx, cl)
					if err != nil {
						return explain(err, cl.project)
					}
					for _, d := range devs {
						if err := l.holding(ctx); err != nil {
							return err
						}
						if _, err := cl.svc.Enterprises.Devices.Delete(d.Name).Context(ctx).Do(); err != nil && !isNotFound(err) {
							return explain(err, cl.project)
						}
						out.DevicesRemoved++
					}
				}
				c.deleteAllTokens(ctx, cl)
				refused := ""
				if in.DeleteEnterprise {
					if err := l.holding(ctx); err != nil {
						return err
					}
					if _, err := cl.svc.Enterprises.Delete(cl.enterprise).Context(ctx).Do(); err == nil || isNotFound(err) {
						out.DeletedAtGoogle = true
					} else {
						refused = explain(err, cl.project).Message
					}
				}
				devs, _, err := c.a.Store.Devices(ctx, store.DeviceFilter{Channel: ID})
				if err != nil {
					return err
				}
				for _, d := range devs {
					for _, dl := range d.Channels {
						if dl.Channel == ID {
							if err := c.a.Unenrolled(ctx, ID, dl.ExternalID); err != nil {
								c.a.Log.Warn("android: unenroll on disconnect", "device", d.ID, "err", err)
							}
						}
					}
				}
				for _, b := range []string{bucketOps, bucketTokens, bucketKnown, bucketHeld, bucketDead} {
					keys, _ := c.a.Store.KVKeys(ctx, b, "")
					for _, k := range keys {
						_ = c.a.Store.KVDelete(ctx, b, k)
					}
				}
				for _, k := range []string{"last_sync", "links_checked", "signup"} {
					_ = c.a.Store.KVDelete(ctx, bucketState, k)
				}
				_ = c.a.Store.DeleteSetting(ctx, setAdoptBefore)
				_ = c.a.Store.DeleteSetting(ctx, setEnterprise)
				_ = c.a.Store.DeleteSetting(ctx, setEnterpriseName)
				c.forgetCheck()
				c.a.Audit(ctx, "android.enterprise.unbind", "android", cl.enterprise, map[string]any{
					"remove_devices": in.RemoveDevices, "delete_enterprise": in.DeleteEnterprise, "deleted_at_google": out.DeletedAtGoogle})
				switch {
				case out.DeletedAtGoogle:
					out.Message = "Disconnected. Google deleted the enterprise and every device in it."
				case in.DeleteEnterprise:
					out.Message = "Disconnected from Forest, but Google did not delete the enterprise (" + refused + "). Its devices were not touched by that. To delete the organization, its owner signs in at https://play.google.com/work, opens Admin Settings and chooses Delete Organization. It can be connected again with android.enterprise.adopt."
				case in.RemoveDevices:
					out.Message = "Disconnected. The devices were removed; the enterprise itself still exists at Google and can be connected again with android.enterprise.adopt."
				default:
					out.Message = "Disconnected from Forest. Nothing was removed from any device: they stay in the enterprise at Google with the last policy they received. The enterprise can be connected again with android.enterprise.adopt."
				}
				return nil
			})
			return out, busyError(err)
		})

	op.Register(r, op.Meta{ID: "android.sync", Method: "POST", Path: "/android/sync", Tag: "android", Role: op.Operator, NoAudit: true,
		Summary:     "Read Android devices from Google now",
		Description: "Forest reads the enterprise's device list from Google about once a minute: new devices are enrolled, inventory and policy results are updated, queued commands are issued, and devices that are gone are marked unenrolled. A new device whose enrollment link Forest can prove was already invalid when it enrolled is removed from the enterprise again (rejected in the result); one Forest cannot judge is held and listed by android.status. This runs that sync immediately and returns what changed, for example right after scanning an enrollment QR code."},
		func(ctx context.Context, _ op.Empty) (*SyncResult, error) {
			res, err := c.SyncNow(ctx)
			if err != nil {
				return nil, explain(err, c.a.Setting(ctx, setProject))
			}
			return res, nil
		})

	type acceptIn struct {
		Device string `json:"device" path:"device" jsonschema:"Google's id for the held device, from held_devices in android.status"`
	}
	notHeld := func() error {
		return op.Errorf(404, "not_found", "no held Android device has that id; android.status lists them")
	}
	op.Register(r, op.Meta{ID: "android.devices.accept", Method: "POST", Path: "/android/held/{device}/accept", Tag: "android", Role: op.Admin,
		Summary:     "Accept a held Android device",
		Description: "A device is held when it is in the enterprise at Google with a Forest enrollment link that no longer works or that this server does not know, and Forest's records neither show that it was enrolled properly nor prove that it was not. This happens after restoring Forest from a backup older than the enrollment, when a link was revoked around the time a device enrolled, and it would also happen if someone enrolled with a leaked link. A held device has no Forest record and Forest sends it nothing. Accept it only if you recognize it: it then appears in Forest without counting against any enrollment link, and keeps the policy it has at Google until you assign it a Forest policy."},
		func(ctx context.Context, in acceptIn) (*SyncResult, error) {
			var res *SyncResult
			err := c.exclusive(ctx, waitInteractive, func(ctx context.Context, l *lease) error {
				h, err := c.heldOne(ctx, in.Device)
				if errors.Is(err, store.ErrNotFound) {
					return notHeld()
				} else if err != nil {
					return err
				}
				raw, _ := json.Marshal(knownDevice{How: knownAccepted, At: h.EnrolledAt})
				if err := c.a.Store.KVSet(ctx, bucketKnown, in.Device, raw); err != nil {
					return err
				}
				res, err = c.syncLocked(ctx, l)
				return err
			})
			if err != nil {
				return nil, explain(busyError(err), c.a.Setting(ctx, setProject))
			}
			return res, nil
		})

	type removeIn struct {
		Device string `json:"device" path:"device" jsonschema:"Google's id for the held device, from held_devices in android.status"`
		Erase  bool   `json:"erase,omitempty" query:"erase" jsonschema:"confirm that the device may be erased. Required unless Google reports a personally owned device with a work profile (needs_erase is false in held_devices)"`
	}
	op.Register(r, op.Meta{ID: "android.devices.remove", Method: "DELETE", Path: "/android/held/{device}", Tag: "android", Role: op.Admin, Destructive: true,
		Summary:     "Remove a held Android device from the enterprise",
		Description: "Removes a held device (see android.devices.accept) from the enterprise at Google. On a personally owned device with a work profile this deletes the work profile and nothing else. On every other device, a fully managed one, a company-owned one with a work profile, or one whose kind Google does not report, THIS CAN FACTORY-RESET THE WHOLE DEVICE, and the call is refused unless erase=true is passed; held_devices in android.status says which case applies (needs_erase). Only held devices can be removed this way; for a device that is in Forest, send it the wipe or unenroll command."},
		func(ctx context.Context, in removeIn) (op.Empty, error) {
			err := c.exclusive(ctx, waitInteractive, func(ctx context.Context, l *lease) error {
				cl, err := c.bound(ctx)
				if err != nil {
					return err
				}
				// Everything is read again here, under the lease: the list an
				// administrator looked at may be minutes old.
				if _, err := c.heldOne(ctx, in.Device); errors.Is(err, store.ErrNotFound) {
					return notHeld()
				} else if err != nil {
					return err
				}
				if _, err := c.a.Store.ChannelLink(ctx, ID, in.Device); err == nil {
					return op.Conflict("this device is enrolled in Forest now; send it the wipe or unenroll command instead")
				} else if !errors.Is(err, store.ErrNotFound) {
					return err
				}
				if k, err := c.known(ctx, in.Device); err != nil {
					return err
				} else if k != nil {
					return op.Conflict("this device has been accepted in the meantime; it appears in Forest at the next sync")
				}
				g, err := cl.svc.Enterprises.Devices.Get(cl.deviceName(in.Device)).Context(ctx).Do()
				if isNotFound(err) {
					return c.a.Store.KVDelete(ctx, bucketHeld, in.Device) // already gone from Google
				} else if err != nil {
					return explain(err, cl.project)
				}
				if needsErase(g.ManagementMode, g.Ownership) && !in.Erase {
					return op.Errorf(409, "erase_required", "%s", eraseRequired(g.ManagementMode, g.Ownership, "call this again with erase=true"))
				}
				if err := l.holding(ctx); err != nil {
					return err
				}
				if _, err := cl.svc.Enterprises.Devices.Delete(g.Name).WipeReasonMessage("This device is not approved by " + c.a.OrgName(ctx) + ".").Context(ctx).Do(); err != nil && !isNotFound(err) {
					return explain(err, cl.project)
				}
				c.a.Audit(ctx, "android.device.remove_held", "android", in.Device, map[string]any{"mode": g.ManagementMode, "ownership": g.Ownership, "erase": in.Erase})
				return c.a.Store.KVDelete(ctx, bucketHeld, in.Device)
			})
			return op.Empty{}, busyError(err)
		})
}

// ---- enterprise signup ----

// signup is a signup link Google has issued and the administrator has not
// completed yet.
type signup struct {
	Name        string    `json:"name"` // signupUrls/...
	StateHash   string    `json:"state_hash"`
	DisplayName string    `json:"display_name"`
	CreatedAt   core.Time `json:"created_at"`
}

func (c *Channel) pendingSignup(ctx context.Context) (*signup, error) {
	raw, err := c.a.Store.KVGet(ctx, bucketState, "signup")
	if err != nil {
		return nil, err
	}
	var p signup
	if err := json.Unmarshal(raw, &p); err != nil || p.Name == "" {
		return nil, store.ErrNotFound
	}
	return &p, nil
}

var (
	errSignupGone  = errors.New("no signup in progress")
	errSignupState = errors.New("the state does not belong to the signup in progress")
)

// completeSignup turns the token Google handed the administrator's browser
// into an enterprise owned by the project, and connects it.
//
// It runs under the lease, and the pending signup is read, checked against
// the caller's state and used all inside it: a second completion (a browser
// retrying the callback, another replica, the manual operation) waits for
// the first, then finds the enterprise connected and creates nothing, and a
// new signup started meanwhile cannot swap the record under a completion.
// state is the value from the callback URL; the manual operation, which an
// administrator is signed in for, passes "". It returns true if this call
// connected the enterprise, false if it was connected already.
func (c *Channel) completeSignup(ctx context.Context, state, enterpriseToken string) (bool, error) {
	connected := false
	err := c.exclusive(ctx, waitInteractive, func(ctx context.Context, _ *lease) error {
		cl, err := c.client(ctx)
		if err != nil {
			return err
		}
		p, err := c.pendingSignup(ctx)
		if errors.Is(err, store.ErrNotFound) {
			if cl.enterprise != "" {
				return nil // someone finished this signup already
			}
			return errSignupGone
		} else if err != nil {
			return err
		}
		if state != "" && subtle.ConstantTimeCompare([]byte(app.HashSecret(state)), []byte(p.StateHash)) != 1 {
			return errSignupState
		}
		if cl.enterprise != "" {
			return op.Conflict("an Android Enterprise is already connected (%s)", cl.enterprise)
		}
		e, err := cl.svc.Enterprises.Create(&androidmanagement.Enterprise{EnterpriseDisplayName: p.DisplayName}).
			ProjectId(cl.project).SignupUrlName(p.Name).EnterpriseToken(enterpriseToken).Context(ctx).Do()
		if err != nil {
			return explain(err, cl.project)
		}
		if e.EnterpriseDisplayName == "" {
			e.EnterpriseDisplayName = p.DisplayName
		}
		connected = true
		return c.bind(ctx, cl, e)
	})
	if errors.Is(err, errSignupGone) {
		return false, op.Conflict("there is no signup in progress. Start again from the Android setup guide")
	}
	return connected, busyError(err)
}

// bind records the enterprise as connected and gives it the policy new
// devices start with. That policy has a name of its own, so writing it
// changes nothing for devices that are already in the enterprise.
func (c *Channel) bind(ctx context.Context, cl *client, e *androidmanagement.Enterprise) error {
	if err := c.a.SetSetting(ctx, setEnterprise, e.Name, false); err != nil {
		return err
	}
	_ = c.a.SetSetting(ctx, setEnterpriseName, e.EnterpriseDisplayName, false)
	_ = c.a.Store.KVDelete(ctx, bucketState, "signup")
	c.forgetCheck()
	c.a.Audit(ctx, "android.enterprise.bind", "android", e.Name, nil)
	c.a.Log.Info("android enterprise connected", "enterprise", e.Name)
	cl.enterprise = e.Name
	if err := c.ensureDefaultPolicy(ctx, cl); err != nil {
		c.a.Log.Warn("android: default policy", "err", err)
	}
	return nil
}

// handleSignupCallback is where Google sends the administrator's browser after
// signup, with ?enterpriseToken=... added. The state value proves the request
// belongs to the signup this server started; it is single use.
func (c *Channel) handleSignupCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	page := func(status int, title, body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">` +
			`<title>` + html.EscapeString(title) + `</title><style>body{font:16px/1.5 system-ui,sans-serif;max-width:34rem;margin:15vh auto;padding:0 1.25rem;color:#1c2b22}a{color:#1f7a4d}</style></head>` +
			`<body><h1>` + html.EscapeString(title) + `</h1><p>` + html.EscapeString(body) + `</p><p><a href="/">Back to Forest</a></p></body></html>`))
	}
	stale := func() {
		page(400, "This signup link is not valid any more", "It belongs to an older attempt. Start again from the Android setup guide in Forest: it creates a fresh link.")
	}
	state := r.URL.Query().Get("state")
	if state == "" {
		stale()
		return
	}
	token := r.URL.Query().Get("enterpriseToken")
	if token == "" {
		// Only say so to a browser that holds the state of the signup in progress.
		if p, err := c.pendingSignup(ctx); err != nil || subtle.ConstantTimeCompare([]byte(app.HashSecret(state)), []byte(p.StateHash)) != 1 {
			stale()
			return
		}
		page(400, "Google did not finish the signup", "No enterprise was created. Start again from the Android setup guide in Forest and complete every step on Google's page.")
		return
	}
	connected, err := c.completeSignup(ctx, state, token)
	var oe *op.Error
	switch {
	case err == nil && connected:
		page(200, "Android Enterprise is connected", "Forest can now enroll Android devices. Return to the Android setup guide for the first enrollment.")
	case err == nil:
		page(200, "Android Enterprise is connected", "This link was already used. Nothing else needs to be done here.")
	case errors.Is(err, errSignupState):
		stale()
	case errors.As(err, &oe) && oe.Status == 409 && c.a.Setting(ctx, setEnterprise) != "" && oe.Code == "conflict":
		page(200, "Android Enterprise is connected", "This link was already used. Nothing else needs to be done here.")
	case errors.As(err, &oe):
		page(400, "The enterprise could not be connected", oe.Message)
	default:
		c.a.Log.Error("android signup callback", "err", err)
		page(400, "The enterprise could not be connected", "Forest could not create the enterprise. The server log has details.")
	}
}

// ---- guide ----

func done(ok bool) string {
	if ok {
		return app.StepDone
	}
	return ""
}

func (c *Channel) Guide(ctx context.Context) (*app.Guide, error) {
	st := c.status(ctx)
	base := c.a.PublicURL(ctx)
	hasKey := st.KeyWorks != nil
	keyOK := hasKey && *st.KeyWorks
	bound := st.Enterprise != "" && keyOK

	g := &app.Guide{ID: ID, Title: "Android phones and tablets", Platforms: platforms,
		Summary: "Connect Forest to Google's Android Management API with your own Google Cloud project, then enroll devices by QR code: fully managed (company-owned) or with a work profile (personal)."}

	intro := []app.Block{
		app.Text("Android management goes through Google. Forest calls Google's **Android Management API** from this server, and Google's own *Android Device Policy* app on each device enforces what Forest asks for. The only Forest app that may go on a phone is the optional companion app, which installs apps from Forest's app library (the last step)."),
		app.Note("info", "What this needs and what Google sees:\n\n- A Google account (a free Gmail account works) and a Google Cloud project. Both are free for this.\n- Devices with Google Play services. Devices without them cannot be managed this way.\n- Device inventory and policies are stored at Google by design: model, serial number, IMEI, installed apps and the settings you enforce.\n- Google limits how many devices a new project may manage and reviews requests for more."),
		app.Link("Google's rules for using the Android Management API", "https://developers.google.com/android/management/permissible-usage"),
		app.Status("Server address is set", base != "", firstNonEmpty(base, "Set it in the Forest setup guide. Google sends your browser back to it when you connect the enterprise.")),
	}

	project := []app.Block{
		app.Text("Everything Forest does at Google happens inside a Google Cloud *project* that you own.\n\n1. Open the Google Cloud console and sign in with a Google account.\n2. If you have never used Google Cloud, accept the terms it shows.\n3. Enter a **Project name**, for example `Forest MDM`, and choose **Create**. No billing account is needed.\n\nTo use a project you already have, pick it from the project list at the top of the console instead."),
		app.Link("Create a Google Cloud project", "https://console.cloud.google.com/projectcreate"),
	}
	api := []app.Block{
		app.Text("1. Open the Android Management API page below.\n2. Check that the project named at the top of the page is the one from the previous step.\n3. Choose **Enable**. After a few seconds the button changes to **Manage**."),
		app.Link("Android Management API in the Google Cloud console", "https://console.cloud.google.com/apis/library/androidmanagement.googleapis.com"),
	}
	account := []app.Block{
		app.Text("A service account is a sign-in for programs. Forest uses it to call Google.\n\n1. Open **Service accounts** below (in the console menu: **IAM & Admin**, then **Service accounts**) and check the project at the top.\n2. Choose **Create service account**. Name it, for example `forest`, and choose **Create and continue**.\n3. Under **Select a role**, search for **Android Management User**, select it, choose **Continue**, then **Done**.\n4. In the list, click the new account's email address, open the **Keys** tab, choose **Add key**, **Create new key**, keep **JSON** selected and choose **Create**.\n\nYour browser downloads a `.json` file. It is the only copy and works like a password: upload it in the next step, then delete the download."),
		app.Link("Service accounts in the Google Cloud console", "https://console.cloud.google.com/iam-admin/serviceaccounts"),
		app.Note("info", "If Google says that creating keys is disabled, the project belongs to a Google Cloud organization with the policy *Disable service account key creation* switched on. An organization administrator can switch it off for this project, or you can use a project under a personal Google account, which has no such policy."),
	}
	key := []app.Block{}
	if hasKey {
		key = append(key,
			app.Status("Google accepts the key", keyOK, firstNonEmpty(st.KeyProblem, "A live call to the Android Management API succeeded.")),
			app.Status("Google Cloud project", true, st.ProjectID),
			app.Status("Service account", true, st.ServiceAccount))
	}
	key = append(key,
		app.Text("Upload the `.json` key file from the previous step. Forest checks it against Google before saving and stores it encrypted. If the check fails, the message says which of the earlier steps to revisit."),
		app.FormBlock(app.Form{Operation: "android.key.upload", Method: "POST", Path: "/api/v1/android/service-account", Submit: "Upload key", Fields: []app.Field{
			{Name: "key", Label: "Service account key file", Type: "file", Accept: ".json,application/json", Required: true,
				Help: "The JSON file Google Cloud downloaded when you created the key."},
		}}))

	enterprise := []app.Block{}
	switch {
	case bound:
		enterprise = append(enterprise,
			app.Status("Android Enterprise connected", true, strings.TrimSpace(st.EnterpriseName+" ("+st.Enterprise+")")),
			app.Text("Devices that enroll belong to this enterprise. To see or delete the organization at Google, sign in at play.google.com/work with the account you used to sign up."))
	case st.Enterprise != "":
		enterprise = append(enterprise, app.Status("Android Enterprise connected", false,
			"Forest is connected to "+st.Enterprise+", but Google does not answer for it: "+st.KeyProblem))
	default:
		enterprise = append(enterprise,
			app.Text("An *Android Enterprise* is your organization as Google sees it. It ties the devices you enroll to your Google Cloud project.\n\n1. Choose **Create signup link** below, then open the link Forest shows.\n2. Sign in to Google with the account that should own the organization. It must **not** already be the administrator of another Android Enterprise (not already bound to another EMM or MDM). A Gmail account works; with a work address Google may first ask you to verify your domain.\n3. Follow Google's steps and accept its terms.\n4. Google sends your browser back to Forest, and this step turns green."),
			app.FormBlock(app.Form{Operation: "android.enterprise.signup", Method: "POST", Path: "/api/v1/android/enterprise/signup", Submit: "Create signup link", Fields: []app.Field{
				{Name: "display_name", Label: "Organization name on devices", Type: "text", Default: c.a.OrgName(ctx)},
				{Name: "admin_email", Label: "Google account (optional)", Type: "email", Placeholder: "admin@example.test", Help: "Prefills the account on Google's page."},
			}}))
		if base == "" {
			enterprise = append(enterprise, app.Note("warning", "Set the server address in the Forest setup guide first. Google sends your browser back to that address after signup."))
		} else {
			enterprise = append(enterprise, app.Note("info", "Google sends your browser to `"+base+"/android/signup/callback`. Only your browser has to reach that address, not Google, so this works on a private network too. Google expects an https address."))
		}
		if st.SignupPending {
			enterprise = append(enterprise,
				app.Wait("Waiting for you to finish Google's signup"),
				app.Text("The form's response contains the link (`url`). If Google's page ended on an error from this server, copy the `enterpriseToken` value from the browser's address bar and submit it here."),
				app.FormBlock(app.Form{Operation: "android.enterprise.complete", Method: "POST", Path: "/api/v1/android/enterprise/complete", Submit: "Finish by hand", Fields: []app.Field{
					{Name: "enterprise_token", Label: "enterpriseToken", Type: "text", Required: true},
				}}))
		}
		if len(st.AvailableEnterprises) > 0 {
			opts := make([]app.Option, len(st.AvailableEnterprises))
			for i, e := range st.AvailableEnterprises {
				opts[i] = app.Option{Value: e.Name, Label: strings.TrimSpace(e.DisplayName + " (" + e.Name + ")")}
			}
			enterprise = append(enterprise,
				app.Note("info", "This Google Cloud project already has an Android Enterprise, for example from an earlier Forest server. You can connect to it instead of signing up again; its devices appear here without being re-enrolled."),
				app.Note("warning", "Connecting changes nothing on the devices that are already in the enterprise: each keeps the policy it has at Google. That changes when you assign such a device a Forest policy. Forest's policy then replaces the old one, and **apps that no Forest policy lists are uninstalled from the device** unless a policy sets `restrictions.app_store` to true. Look at a device's installed apps in Forest before assigning it a policy."),
				app.FormBlock(app.Form{Operation: "android.enterprise.adopt", Method: "POST", Path: "/api/v1/android/enterprise/adopt", Submit: "Connect this enterprise", Fields: []app.Field{
					{Name: "name", Label: "Existing enterprise", Type: "select", Required: true, Options: opts, Default: opts[0].Value},
				}}))
		}
	}

	enroll := []app.Block{
		app.Text("Create an enrollment link under **Enrollment** and open it on a computer. It shows two ways in for Android:\n\n- **Company-owned device (fully managed).** The device must be new or factory reset. On the very first screen (*Welcome* / *Hi there*), tap the same spot **six times**. A QR reader opens (the device may ask for Wi-Fi first to download it). Scan the QR code from the enrollment page and follow the prompts.\n- **Personal device (work profile).** Open the enrollment link on the phone itself, or scan the work profile QR code with its camera, and follow the prompts. Work apps get a briefcase badge; personal apps and data stay private."),
		app.Note("info", "A new device shows up under **Devices** within a minute or two, once it has finished setup and Forest has read the device list from Google."),
	}
	if bound {
		enroll = append(enroll,
			app.FormBlock(app.Form{Operation: "android.sync", Method: "POST", Path: "/api/v1/android/sync", Submit: "Check for new devices now"}),
			app.Wait("Waiting for the first Android device"))
		if st.LastSyncProblem != "" {
			enroll = append(enroll, app.Status("Reading devices from Google", false, st.LastSyncProblem))
		} else if !st.LastSyncAt.IsZero() {
			enroll = append(enroll, app.Status("Reading devices from Google", true, "Last read "+st.LastSyncAt.Format(time.RFC3339)+"."))
		}
		if n := len(st.HeldDevices); n > 0 {
			var names []string
			for _, h := range st.HeldDevices {
				names = append(names, strings.TrimSpace(h.Name+" "+h.Serial)+" (`"+h.ID+"`)")
			}
			enroll = append(enroll, app.Note("warning", fmt.Sprintf("%d device(s) are in the enterprise at Google but are held: their enrollment link no longer works or is not known to this server, and Forest's records neither show that they enrolled properly nor prove that they did not: %s. Forest sends a held device nothing. If you recognize a device, accept it with `android.devices.accept`; otherwise remove it with `android.devices.remove`. Removing deletes the work profile on a personally owned device; any other device can be erased completely, and the removal then asks for `erase=true`.", n, strings.Join(names, ", "))))
		}
	}

	companion := []app.Block{
		app.Text("Google installs only Google Play apps on the devices it manages. To put apps from Forest's **Apps** library on them, Forest uses its companion app: devices whose policies list a library app get the companion app, and it downloads each app from Forest and has Android Device Policy install it.\n\n1. Build the companion app with `make android-companion` and sign it with your own key. Keep the key: managed Google Play accepts later uploads only when they are signed with it.\n2. Publish it as a **private app** for your enterprise in managed Google Play. Only your enterprise sees it.\n3. Enter its package name below."),
		app.Note("info", "This works on **fully managed** devices only: Google does not install apps from outside Google Play on a work profile. Devices download the apps from this server's public address, which must be https."),
	}
	if st.CompanionPackage != "" {
		companion = append(companion, app.Status("Companion app set", true, "`"+st.CompanionPackage+"`. Library apps in a policy go to fully managed devices through it."))
	}
	companion = append(companion,
		app.FormBlock(app.Form{Operation: "android.companion.set", Method: "PUT", Path: "/api/v1/android/companion", Submit: "Save", Fields: []app.Field{
			{Name: "package", Label: "Companion app package name", Type: "text", Default: st.CompanionPackage, Placeholder: "se.alphabeti.forest.companion",
				Help: "As published in managed Google Play. The default build is se.alphabeti.forest.companion. Leave empty to stop using the companion app."},
		}}))

	g.Steps = []app.Step{
		{ID: "before", Title: "Before you start", State: done(base != ""), Blocks: intro},
		{ID: "project", Title: "Create or pick a Google Cloud project", State: done(keyOK), Blocks: project},
		{ID: "api", Title: "Enable the Android Management API", State: done(keyOK), Blocks: api},
		{ID: "service_account", Title: "Create a service account and download its key", State: done(keyOK), Blocks: account},
		{ID: "key", Title: "Upload the key", State: done(keyOK), Blocks: key},
		{ID: "enterprise", Title: "Connect an Android Enterprise", State: done(bound), Blocks: enterprise},
		{ID: "enroll", Title: "Enroll the first device", State: done(bound && st.Devices > 0), Blocks: enroll},
		{ID: "companion", Title: "Install apps from the Forest library", Optional: true, State: done(st.CompanionPackage != ""), Blocks: companion},
	}
	return g.Finish(), nil
}

// signupCallbackURL is the address Google sends the browser back to.
func signupCallbackURL(base, state string) string {
	return base + "/android/signup/callback?state=" + url.QueryEscape(state)
}
