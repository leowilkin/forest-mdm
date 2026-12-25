package apple

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/micromdm/plist"
	"github.com/smallstep/pkcs7"
	"github.com/smallstep/scep"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/store"
)

const pendingBucket = "apple.pending"
const enrollmentID = "org.forestmdm.enrollment"

// smallstep/scep uses package-wide PKCS#7 defaults when constructing a
// CertRep. Configure them once before any clients run so they match GetCACaps.
func init() {
	pkcs7.ContentEncryptionAlgorithm = pkcs7.EncryptionAlgorithmAES128CBC
	if err := pkcs7.SetDefaultDigestAlgorithm(pkcs7.OIDDigestAlgorithmSHA256); err != nil {
		panic(err)
	}
}

func fingerprint(cert *x509.Certificate) string { return fmt.Sprintf("%x", sha256.Sum256(cert.Raw)) }

func (c *channel) authority(ctx context.Context) (*x509.Certificate, *rsa.PrivateKey, error) {
	var pair keyPair
	err := c.load(ctx, keys, "ca", &pair)
	if errors.Is(err, store.ErrNotFound) {
		err = c.a.Store.WithKVLock(ctx, keys, "ca", func(ctx context.Context) error {
			if err := c.load(ctx, keys, "ca", &pair); !errors.Is(err, store.ErrNotFound) {
				return err
			}
			key, err := rsa.GenerateKey(rand.Reader, 3072)
			if err != nil {
				return err
			}
			now := time.Now()
			template := &x509.Certificate{Subject: pkix.Name{CommonName: "Forest device identity CA"}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(20, 0, 0),
				IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment}
			der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
			if err != nil {
				return err
			}
			pair = keyPair{der, x509.MarshalPKCS1PrivateKey(key)}
			return c.save(ctx, keys, "ca", pair)
		})
	}
	if err != nil {
		return nil, nil, err
	}
	cert, err := x509.ParseCertificate(pair.Certificate)
	if err != nil {
		return nil, nil, err
	}
	key, err := x509.ParsePKCS1PrivateKey(pair.Key)
	return cert, key, err
}

// A download authorizes one SCEP key. Keep the token secret out of the
// installed profile and check the token again at every enrollment stage.
type pending struct {
	TokenID     string
	Certificate []byte
	Auth        *identity
}

func pendingKey(challenge string) string {
	expires, _, _ := strings.Cut(challenge, ".")
	return expires + "." + app.HashSecret(challenge)[:40]
}
func (c *channel) pending(ctx context.Context, id string) (pending, *core.EnrollmentToken, error) {
	var p pending
	prefix, _, _ := strings.Cut(id, ".")
	exp, err := strconv.ParseInt(prefix, 10, 64)
	if err != nil || exp <= time.Now().Unix() {
		return p, nil, denied
	}
	if err = c.load(ctx, pendingBucket, id, &p); err != nil {
		return p, nil, err
	}
	tok, err := c.a.Store.EnrollmentToken(ctx, p.TokenID)
	if err != nil {
		return p, nil, err
	}
	if !tok.Usable() {
		return p, nil, denied
	}
	return p, tok, nil
}

func (c *channel) profile(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	tok, err := c.a.Store.EnrollmentTokenBySecret(ctx, r.URL.Query().Get("token"))
	if err != nil || !tok.Usable() || !c.Ready(ctx) {
		http.Error(w, "Use a current enrollment link.", 403)
		return
	}
	_, topic, err := c.pushCert(ctx)
	if err != nil {
		http.Error(w, "Check Apple push setup.", 503)
		return
	}
	base := c.a.PublicURL(ctx) + "/mdm/apple/"
	challenge := fmt.Sprintf("%d.%s", time.Now().Add(30*time.Minute).Unix(), app.NewSecret(24))
	id := pendingKey(challenge)
	if err = c.save(ctx, pendingBucket, id, pending{TokenID: tok.ID}); err != nil {
		http.Error(w, "Try downloading again.", 503)
		return
	}
	identity := payload("com.apple.security.scep", enrollmentID+".scep", "Forest device identity", dict{"PayloadContent": dict{
		"URL": base + "scep", "Subject": [][][]string{{{"CN", id}}}, "Challenge": challenge, "Key Type": "RSA", "Keysize": 2048, "Key Usage": 5, "KeyIsExtractable": false}})
	management := payload("com.apple.mdm", enrollmentID+".mdm", "Forest management", dict{
		"IdentityCertificateUUID": identity["PayloadUUID"], "Topic": topic, "ServerURL": base + "connect", "CheckInURL": base + "checkin",
		"SignMessage": true, "CheckOutWhenRemoved": true, "AccessRights": 8191, "ServerCapabilities": []string{"com.apple.mdm.per-user-connections"}})
	raw, err := plist.Marshal(payload("Configuration", enrollmentID, "Forest management", dict{"PayloadScope": "System", "PayloadOrganization": c.a.OrgName(ctx), "PayloadContent": []dict{identity, management}}))
	if err != nil {
		http.Error(w, "Try downloading again.", 500)
		return
	}
	w.Header().Set("Content-Type", "application/x-apple-aspen-config")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `attachment; filename="forest.mobileconfig"`)
	w.Write(raw)
}

func (c *channel) scep(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ca, key, err := c.authority(ctx)
	if err != nil {
		http.Error(w, "Device CA unavailable.", 503)
		return
	}
	switch r.URL.Query().Get("operation") {
	case "GetCACaps":
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, "SHA-256\nAES\nPOSTPKIOperation\nSCEPStandard\n")
	case "GetCACert":
		w.Header().Set("Content-Type", "application/x-x509-ca-cert")
		w.Write(ca.Raw)
	case "PKIOperation":
		var data []byte
		if r.Method == "GET" {
			data, err = base64.StdEncoding.DecodeString(strings.ReplaceAll(r.URL.Query().Get("message"), " ", "+"))
		} else {
			data, err = io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		}
		if err != nil {
			http.Error(w, "Invalid SCEP request.", 400)
			return
		}
		msg, err := scep.ParsePKIMessage(data)
		if err != nil || msg.MessageType != scep.PKCSReq || msg.DecryptPKIEnvelope(ca, key) != nil {
			http.Error(w, "Invalid SCEP request.", 400)
			return
		}
		var reply *scep.PKIMessage
		crt, err := c.issue(ctx, ca, key, msg.CSRReqMessage)
		if err != nil {
			reply, err = msg.Fail(ca, key, scep.BadRequest)
		} else {
			reply, err = msg.Success(ca, key, crt)
		}
		if err != nil {
			http.Error(w, "Could not issue a device identity.", 400)
			return
		}
		w.Header().Set("Content-Type", "application/x-pki-message")
		w.Write(reply.Raw)
	default:
		http.Error(w, "Unsupported SCEP request.", 400)
	}
}

func (c *channel) issue(ctx context.Context, ca *x509.Certificate, key *rsa.PrivateKey, msg *scep.CSRReqMessage) (*x509.Certificate, error) {
	pub, ok := msg.CSR.PublicKey.(*rsa.PublicKey)
	if !ok || pub.N.BitLen() < 2048 || pub.N.BitLen() > 4096 || len(msg.ChallengePassword) > 100 {
		return nil, denied
	}
	id := pendingKey(msg.ChallengePassword)
	var cert *x509.Certificate
	err := c.a.Store.WithKVLock(ctx, pendingBucket, id, func(ctx context.Context) error {
		p, _, err := c.pending(ctx, id)
		if err != nil {
			return err
		}
		if len(p.Certificate) > 0 {
			cert, err = x509.ParseCertificate(p.Certificate)
			if err != nil || !bytes.Equal(cert.RawSubjectPublicKeyInfo, msg.CSR.RawSubjectPublicKeyInfo) {
				return denied
			}
			return nil
		}
		now := time.Now()
		template := &x509.Certificate{Subject: pkix.Name{CommonName: id}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(5, 0, 0),
			BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
		p.Certificate, err = x509.CreateCertificate(rand.Reader, template, ca, pub, key)
		if err != nil {
			return err
		}
		cert, err = x509.ParseCertificate(p.Certificate)
		if err != nil {
			return err
		}
		return c.save(ctx, pendingBucket, id, p)
	})
	return cert, err
}
