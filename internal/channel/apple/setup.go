package apple

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/micromdm/nanomdm/cryptoutil"

	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

const keys = "apple.keys"

type keyPair struct {
	Certificate, Key []byte
}

func (c *channel) save(ctx context.Context, bucket, key string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.a.Store.KVSet(ctx, bucket, key, c.a.Encrypt(data))
}

func (c *channel) load(ctx context.Context, bucket, key string, v any) error {
	b, err := c.a.Store.KVGet(ctx, bucket, key)
	if err != nil {
		return err
	}
	data, err := c.a.Decrypt(b)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func privatePEM(key *rsa.PrivateKey) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

type status struct {
	HTTPS         bool      `json:"https"`
	CAFingerprint string    `json:"ca_sha256"`
	CSRReady      bool      `json:"csr_ready"`
	Topic         string    `json:"topic,omitempty"`
	Expires       core.Time `json:"expires_at"`
	Valid         bool      `json:"valid"`
	RenewSoon     bool      `json:"renew_soon"`
}

func https(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && u.RawQuery == ""
}

func (c *channel) status(ctx context.Context, _ op.Empty) (status, error) {
	var s status
	ca, _, err := c.authority(ctx)
	if err != nil {
		return s, err
	}
	s.HTTPS = https(c.a.PublicURL(ctx))
	s.CAFingerprint = fingerprint(ca)
	_, err = c.a.Store.KVGet(ctx, keys, "csr")
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return s, err
	}
	s.CSRReady = err == nil
	cert, topic, err := c.pushCert(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	s.Topic = topic
	s.Expires = core.At(cert.Leaf.NotAfter)
	s.Valid = valid(cert.Leaf)
	s.RenewSoon = time.Until(cert.Leaf.NotAfter) <= 30*24*time.Hour
	return s, nil
}

func valid(cert *x509.Certificate) bool {
	now := time.Now()
	return !now.Before(cert.NotBefore) && now.Before(cert.NotAfter)
}

func (c *channel) Ready(ctx context.Context) bool {
	if !https(c.a.PublicURL(ctx)) {
		return false
	}
	cert, _, err := c.pushCert(ctx)
	return err == nil && valid(cert.Leaf)
}

func (c *channel) pushCert(ctx context.Context) (tls.Certificate, string, error) {
	var pair keyPair
	if err := c.load(ctx, keys, "push", &pair); err != nil {
		return tls.Certificate{}, "", err
	}
	cert, err := tls.X509KeyPair(pair.Certificate, pair.Key)
	if err != nil {
		return cert, "", err
	}
	topic, err := cryptoutil.TopicFromCert(cert.Leaf)
	return cert, topic, err
}

func (c *channel) generate(ctx context.Context, _ op.Empty) (status, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return status{}, err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "Forest MDM Push"}}, key)
	if err != nil {
		return status{}, err
	}
	pair := keyPair{pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csr}), privatePEM(key)}
	err = c.a.Store.WithKVLock(ctx, keys, "push", func(ctx context.Context) error {
		return c.save(ctx, keys, "csr", pair)
	})
	if err != nil {
		return status{}, err
	}
	return c.status(ctx, op.Empty{})
}

func (c *channel) download(ctx context.Context, _ op.Empty) (*op.File, error) {
	var pair keyPair
	if err := c.load(ctx, keys, "csr", &pair); err != nil {
		return nil, err
	}
	return &op.File{Name: "forest.csr", ContentType: "application/pkcs10", Data: pair.Certificate}, nil
}

type upload struct {
	Certificate string `json:"certificate" jsonschema:"The PEM certificate from the Apple Push Certificates Portal."`
	Key         string `json:"key,omitempty" jsonschema:"Matching unencrypted PEM private key. Omit for a request generated here."`
}

func (c *channel) upload(ctx context.Context, in upload) (status, error) {
	err := c.a.Store.WithKVLock(ctx, keys, "push", func(ctx context.Context) error {
		pair := keyPair{[]byte(in.Certificate), []byte(in.Key)}
		if in.Key == "" {
			var pending keyPair
			if err := c.load(ctx, keys, "csr", &pending); errors.Is(err, store.ErrNotFound) {
				return op.Invalid("key", "choose the matching private key or generate a request in Forest first")
			} else if err != nil {
				return err
			}
			pair.Key = pending.Key
		}
		cert, err := tls.X509KeyPair(pair.Certificate, pair.Key)
		if err != nil {
			return op.Invalid("certificate", "choose a PEM certificate and its matching private key")
		}
		topic, err := cryptoutil.TopicFromCert(cert.Leaf)
		if err != nil || !strings.HasPrefix(topic, "com.apple.mgmt.") || cert.Leaf.IsCA {
			return op.Invalid("certificate", "download an MDM push certificate from the Apple Push Certificates Portal")
		}
		if !valid(cert.Leaf) {
			return op.Invalid("certificate", "check the server clock and upload a current certificate")
		}
		if _, prev, err := c.pushCert(ctx); err == nil && topic != prev {
			return op.Conflict("the topic changed. Renew the existing certificate with the same Apple Account")
		} else if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err = c.save(ctx, keys, "push", pair); err != nil {
			return err
		}
		return c.a.Store.KVDelete(ctx, keys, "csr")
	})
	if err != nil {
		return status{}, err
	}
	return c.status(ctx, op.Empty{})
}

func (c *channel) Operations(r *op.Registry) {
	op.Register(r, op.Meta{ID: "apple.status", Method: "GET", Path: "/apple/status", Tag: ID, Role: op.Viewer, Summary: "Check Apple enrollment setup", Description: "Show the device CA fingerprint, HTTPS setting, push topic and certificate expiry. Validity checks use the local clock and key pair."}, c.status)
	op.Register(r, op.Meta{ID: "apple.csr.generate", Method: "POST", Path: "/apple/csr", Tag: ID, Role: op.Admin, Destructive: true, Summary: "Generate a push certificate request", Description: "Replace the pending request and its key. The current push certificate stays active. Download the request for an MDM vendor to sign."}, c.generate)
	op.Register(r, op.Meta{ID: "apple.csr.download", Method: "GET", Path: "/apple/csr", Tag: ID, Role: op.Admin, Summary: "Download the pending push request", Description: "Give this public CSR to your vendor for signing before using Apple’s portal. The private key stays in Forest."}, c.download)
	op.Register(r, op.Meta{ID: "apple.push_cert.upload", Method: "POST", Path: "/apple/push-certificate", Tag: ID, Role: op.Admin, Summary: "Install or renew the Apple push certificate", Description: "Check the key, MDM topic and dates before activating the certificate. Renewals must keep the original topic."}, c.upload)
}
