package windows

import (
	"bytes"
	"context"
	"crypto/md5" // OMA-DM 1.2 DIGEST
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
)

const (
	discoveryNS  = "http://schemas.microsoft.com/windows/management/2012/01/enrollment"
	enrollmentNS = "http://schemas.microsoft.com/windows/pki/2009/01/enrollment"
	securityNS   = "http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-secext-1.0.xsd"
	tokenNS      = "http://schemas.microsoft.com/5.0.0.0/ConfigurationManager/Enrollment/"
)

var b64 = base64.StdEncoding

type envelope struct {
	XMLName  xml.Name `xml:"Envelope"`
	Message  string   `xml:"Header>MessageID"`
	Username string   `xml:"Header>Security>UsernameToken>Username"`
	Password string   `xml:"Header>Security>UsernameToken>Password"`
	Discover *struct {
		Email string `xml:"request>EmailAddress"`
	} `xml:"Body>Discover"`
	Policies *struct{} `xml:"Body>GetPolicies"`
	Request  *struct {
		Token struct {
			Type string `xml:"ValueType,attr"`
			Data string `xml:",chardata"`
		} `xml:"BinarySecurityToken"`
		Context []struct {
			Name  string `xml:"Name,attr"`
			Value string `xml:"Value"`
		} `xml:"AdditionalContext>ContextItem"`
	} `xml:"Body>RequestSecurityToken"`
}

func escape(s string) string {
	var buf strings.Builder
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

// Reject trailing documents too. Windows sometimes prefixes UTF-8 with a BOM.
func decode(data []byte, v any) bool {
	dec := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})))
	if dec.Decode(v) != nil {
		return false
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return true
		}
		t, ok := tok.(xml.CharData)
		if err != nil || !ok || len(bytes.TrimSpace(t)) != 0 {
			return false
		}
	}
}

func (e *envelope) reply(w http.ResponseWriter, code int, action, body string) {
	var security string
	if action == enrollmentNS+"/RSTRC/wstep" {
		now := time.Now().UTC()
		security = `<o:Security s:mustUnderstand="1"><u:Timestamp u:Id="_0"><u:Created>` + now.Add(-time.Minute).Format(time.RFC3339) + `</u:Created><u:Expires>` + now.Add(5*time.Minute).Format(time.RFC3339) + `</u:Expires></u:Timestamp></o:Security>`
	}
	w.Header().Set("Content-Type", "application/soap+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	payload := fmt.Sprintf(`<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://www.w3.org/2005/08/addressing" xmlns:o="%s" xmlns:u="http://docs.oasis-open.org/wss/2004/01/oasis-200401-wss-wssecurity-utility-1.0.xsd" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
<s:Header><a:Action s:mustUnderstand="1">%s</a:Action><a:RelatesTo>%s</a:RelatesTo>%s</s:Header><s:Body>%s</s:Body></s:Envelope>`, securityNS, action, escape(e.Message), security, body)
	// MS-MDE2 clients require a non-chunked policy response.
	w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
	w.WriteHeader(code)
	_, _ = io.WriteString(w, payload)
}
func (e *envelope) fault(w http.ResponseWriter, code int, msg string) {
	e.reply(w, code, "http://www.w3.org/2005/08/addressing/fault", `<s:Fault><s:Code><s:Value>s:Sender</s:Value></s:Code><s:Reason><s:Text xml:lang="en-US">`+escape(msg)+`</s:Text></s:Reason></s:Fault>`)
}
func addressOK(email, domain string) bool {
	name, d, ok := strings.Cut(strings.TrimSpace(email), "@")
	return ok && name != "" && !strings.ContainsAny(name, " \t\r\n") && strings.EqualFold(d, domain)
}

func (c *channel) soap(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s := c.status(ctx)
	if !s.Ready {
		http.NotFound(w, r)
		return
	}
	var e envelope
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || !decode(data, &e) || e.Message == "" {
		http.Error(w, "invalid enrollment message", 400)
		return
	}
	if r.URL.Path == discoveryPath {
		if e.Discover == nil || !addressOK(e.Discover.Email, s.Domain) {
			e.fault(w, 400, "Use an address at the configured enrollment domain.")
			return
		}
		e.reply(w, 200, discoveryNS+"/IDiscoveryService/DiscoverResponse", fmt.Sprintf(`<DiscoverResponse xmlns="%s"><DiscoverResult><AuthPolicy>OnPremise</AuthPolicy><EnrollmentVersion>4.0</EnrollmentVersion><EnrollmentPolicyServiceUrl>%s</EnrollmentPolicyServiceUrl><EnrollmentServiceUrl>%s</EnrollmentServiceUrl></DiscoverResult></DiscoverResponse>`, discoveryNS, escape(s.PublicURL+policyPath), escape(s.PublicURL+enrollmentPath)))
		return
	}
	tok, err := c.a.Store.EnrollmentTokenBySecret(ctx, e.Password)
	if err != nil || !tok.Usable() || !addressOK(e.Username, s.Domain) {
		e.fault(w, 403, "Check the enrollment address and copy a valid Forest enrollment password.")
		return
	}
	if r.URL.Path == policyPath {
		if e.Policies == nil {
			e.fault(w, 400, "Request enrollment policy first.")
			return
		}
		e.reply(w, 200, enrollmentNS+"policy/IPolicy/GetPoliciesResponse", certificatePolicy)
		return
	}
	if e.Request == nil || e.Request.Token.Type != enrollmentNS+"#PKCS10" {
		e.fault(w, 400, "Send a PKCS#10 certificate request.")
		return
	}
	attrs := map[string]string{}
	for _, attr := range e.Request.Context {
		attrs[attr.Name] = strings.TrimSpace(attr.Value)
	}
	id := attrs["DeviceID"]
	der, err := b64.DecodeString(strings.TrimSpace(e.Request.Token.Data))
	csr := parseCSR(der)
	if id == "" || len(id) > 256 || err != nil || csr == nil {
		e.fault(w, 400, "Start enrollment again with a valid device ID and signed RSA request.")
		return
	}
	ca, err := c.authority(ctx)
	if err != nil {
		e.fault(w, 503, "Ask the administrator to check the Windows enrollment authority.")
		return
	}
	leaf := &x509.Certificate{Subject: pkix.Name{CommonName: id}, NotBefore: time.Now().Add(-5 * time.Minute), NotAfter: time.Now().Add(365 * 24 * time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, BasicConstraintsValid: true}
	cert, err := x509.CreateCertificate(rand.Reader, leaf, ca.cert, csr.PublicKey, ca.key)
	if err != nil {
		e.fault(w, 503, "Certificate issuance failed. Try again later.")
		return
	}
	secret := app.NewSecret(32)
	// Bind APPSRV to the issued certificate rather than a user-selected
	// name. Behind a TLS terminator the challenge proves possession of the
	// matching enrollment secret, not possession of the RSA private key.
	username := fmt.Sprintf("%x", sha256.Sum256(cert))
	verifier := md5.Sum([]byte(username + ":" + secret))
	state, _ := json.Marshal(identity{Verifier: c.a.Encrypt(verifier[:]), Poll: s.PollMinutes})
	// A reusable enrollment password does not authorize replacing an existing
	// identity. Never use caller-supplied hardware identifiers to select a link.
	ctx, release, ok := c.acquire(ctx, id)
	if !ok {
		e.fault(w, 409, "This device is already enrolling or syncing. Wait for it to finish and check its enrollment.")
		return
	}
	defer release()
	_, err = c.a.Enroll(ctx, app.EnrollRequest{Channel: ID, ExternalID: id, Platform: core.Windows, Name: attrs["DeviceName"], HardwareUUID: attrs["HWDevID"], OSVersion: attrs["OSVersion"], Token: tok, State: state})
	if err != nil {
		var oe *op.Error
		if errors.As(err, &oe) {
			e.fault(w, oe.Status, oe.Message)
		} else {
			e.fault(w, 503, "Unable to save enrollment. Try again later.")
		}
		return
	}
	doc := provision(s, username, secret, attrs["EnrollmentType"], ca.cert.Raw, cert)
	e.reply(w, 200, enrollmentNS+"/RSTRC/wstep", `<RequestSecurityTokenResponseCollection xmlns="http://docs.oasis-open.org/ws-sx/ws-trust/200512"><RequestSecurityTokenResponse><TokenType>`+tokenNS+`DeviceEnrollmentToken</TokenType><RequestedSecurityToken><o:BinarySecurityToken ValueType="`+tokenNS+`DeviceEnrollmentProvisionDoc" EncodingType="`+securityNS+`#base64binary">`+b64.EncodeToString([]byte(doc))+`</o:BinarySecurityToken></RequestedSecurityToken><RequestID xmlns="`+enrollmentNS+`">0</RequestID><DispositionMessage xmlns="`+enrollmentNS+`"/></RequestSecurityTokenResponse></RequestSecurityTokenResponseCollection>`)
}

// Some Windows clients encode ! or NUL in a PrintableString subject.
// We issue our own subject and ignore all requested extensions. For these
// requests treat the subject as opaque, retaining the exact signed bytes.
// Only accept the RSA/SHA-256 algorithm advertised by our XCEP policy.
func parseCSR(der []byte) *x509.CertificateRequest {
	req, err := x509.ParseCertificateRequest(der)
	if err != nil {
		var wire struct {
			Info struct {
				Raw        asn1.RawContent
				Version    int
				Subject    asn1.RawValue
				SPKI       asn1.RawValue
				Attributes asn1.RawValue `asn1:"tag:0,optional"`
			}
			Algorithm pkix.AlgorithmIdentifier
			Signature asn1.BitString
		}
		rest, err := asn1.Unmarshal(der, &wire)
		if err != nil || len(rest) != 0 || wire.Info.Version != 0 || wire.Info.Subject.Tag != asn1.TagSequence ||
			!wire.Algorithm.Algorithm.Equal(asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 11}) ||
			wire.Signature.BitLength != len(wire.Signature.Bytes)*8 {
			return nil
		}
		key, err := x509.ParsePKIXPublicKey(wire.Info.SPKI.FullBytes)
		if err != nil {
			return nil
		}
		req = &x509.CertificateRequest{PublicKey: key, RawTBSCertificateRequest: wire.Info.Raw, Signature: wire.Signature.Bytes, SignatureAlgorithm: x509.SHA256WithRSA}
	}

	key, ok := req.PublicKey.(*rsa.PublicKey)
	if !ok || key.N.BitLen() < 2048 || key.N.BitLen() > 8192 || req.SignatureAlgorithm != x509.SHA256WithRSA && req.SignatureAlgorithm != x509.SHA256WithRSAPSS || req.CheckSignature() != nil {
		return nil
	}
	return req
}

type issuer struct {
	cert *x509.Certificate
	key  *rsa.PrivateKey
}

func (c *channel) authority(ctx context.Context) (issuer, error) {
	const bucket = "windows.ca"
	raw, err := c.a.Store.KVGet(ctx, bucket, provider)
	if errors.Is(err, store.ErrNotFound) {
		key, err := rsa.GenerateKey(rand.Reader, 3072)
		if err != nil {
			return issuer{}, err
		}
		t := &x509.Certificate{Subject: pkix.Name{CommonName: "Forest Windows Device CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(15, 0, 0), IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
		der, err := x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
		if err != nil {
			return issuer{}, err
		}
		encoded, _ := json.Marshal([2][]byte{der, x509.MarshalPKCS1PrivateKey(key)})
		// Concurrent bootstraps all reload the winning key pair.
		if _, err = c.a.Store.Exec(ctx, "INSERT INTO kv (bucket,key,value) VALUES (?,?,?) ON CONFLICT (bucket,key) DO NOTHING", bucket, provider, c.a.Encrypt(encoded)); err != nil {
			return issuer{}, err
		}
		return c.authority(ctx)
	}
	if err != nil {
		return issuer{}, err
	}
	plain, err := c.a.Decrypt(raw)
	if err != nil {
		return issuer{}, err
	}
	var pair [2][]byte
	if err = json.Unmarshal(plain, &pair); err != nil {
		return issuer{}, err
	}
	cert, err := x509.ParseCertificate(pair[0])
	if err != nil {
		return issuer{}, err
	}
	key, err := x509.ParsePKCS1PrivateKey(pair[1])
	if err != nil {
		return issuer{}, err
	}
	if time.Now().Add(365 * 24 * time.Hour).After(cert.NotAfter) {
		return issuer{}, errors.New("Windows CA expires within a year")
	}
	return issuer{cert, key}, nil
}
