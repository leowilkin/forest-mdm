package windows

import (
	"crypto/sha1" // CertificateStore uses SHA-1 thumbprints as node names.
	"fmt"
	"strconv"

	"forestmdm/internal/app"
)

// MS-XCEP 3.1.4.1.3.1. Use RSA/SHA-256, preferring a TPM-backed key.
// The client retains the private key. Automatic certificate renewal is not enabled.
const certificatePolicy = `<GetPoliciesResponse xmlns="http://schemas.microsoft.com/windows/pki/2009/01/enrollmentpolicy">
<response><policyID>Forest</policyID><policyFriendlyName>Forest Windows</policyFriendlyName>
<nextUpdateHours xsi:nil="true"/><policiesNotChanged xsi:nil="true"/>
<policies><policy><policyOIDReference>2</policyOIDReference><cAs xsi:nil="true"/>
<attributes><commonName>ForestDevice</commonName><policySchema>3</policySchema>
<certificateValidity><validityPeriodSeconds>31536000</validityPeriodSeconds><renewalPeriodSeconds>0</renewalPeriodSeconds></certificateValidity>
<permission><enroll>true</enroll><autoEnroll>false</autoEnroll></permission>
<privateKeyAttributes><minimalKeyLength>2048</minimalKeyLength><keySpec xsi:nil="true"/><keyUsageProperty xsi:nil="true"/>
<permissions xsi:nil="true"/><algorithmOIDReference>1</algorithmOIDReference>
<cryptoProviders><provider>Microsoft Platform Crypto Provider</provider><provider>Microsoft Software Key Storage Provider</provider></cryptoProviders></privateKeyAttributes>
<revision><majorRevision>1</majorRevision><minorRevision>0</minorRevision></revision>
<supersededPolicies xsi:nil="true"/><privateKeyFlags xsi:nil="true"/><subjectNameFlags xsi:nil="true"/>
<enrollmentFlags xsi:nil="true"/><generalFlags xsi:nil="true"/><hashAlgorithmOIDReference>0</hashAlgorithmOIDReference>
<rARequirements xsi:nil="true"/><keyArchivalAttributes xsi:nil="true"/><extensions xsi:nil="true"/>
</attributes></policy></policies></response><cAs xsi:nil="true"/>
<oIDs>
<oID><value>2.16.840.1.101.3.4.2.1</value><group>1</group><oIDReferenceID>0</oIDReferenceID><defaultName>SHA256</defaultName></oID>
<oID><value>1.2.840.113549.1.1.1</value><group>3</group><oIDReferenceID>1</oIDReferenceID><defaultName>RSA</defaultName></oID>
<oID><value>1.3.6.1.5.5.7.3.2</value><group>9</group><oIDReferenceID>2</oIDReferenceID><defaultName>ForestDevice</defaultName></oID>
</oIDs></GetPoliciesResponse>`

func provision(s status, id, secret, kind string, ca, leaf []byte) string {
	store := "User"
	if kind == "Device" {
		store = "System"
	}
	certificate := func(der []byte) string {
		return fmt.Sprintf(`<characteristic type="%X"><parm name="EncodedCertificate" value="%s"/></characteristic>`, sha1.Sum(der), b64.EncodeToString(der))
	}
	// Bootstrap nonces never authorize a request. The first session must answer
	// a fresh challenge. HTTPS authenticates the server.
	return fmt.Sprintf(`<wap-provisioningdoc version="1.1">
<characteristic type="CertificateStore">
 <characteristic type="Root"><characteristic type="System">%s</characteristic></characteristic>
 <characteristic type="My"><characteristic type="%s">%s<characteristic type="PrivateKeyContainer"/></characteristic></characteristic>
</characteristic>
<characteristic type="APPLICATION">
 <parm name="APPID" value="w7"/><parm name="PROVIDER-ID" value="Forest"/><parm name="NAME" value="Forest"/>
 <parm name="ADDR" value="%s"/><parm name="DEFAULTENCODING" value="application/vnd.syncml.dm+xml"/>
 <parm name="CONNRETRYFREQ" value="3"/><parm name="INITIALBACKOFFTIME" value="30000"/><parm name="MAXBACKOFFTIME" value="120000"/>
 <parm name="BACKCOMPATRETRYDISABLED"/>
 <characteristic type="APPAUTH">
  <parm name="AAUTHLEVEL" value="CLIENT"/><parm name="AAUTHTYPE" value="DIGEST"/>
  <parm name="AAUTHSECRET" value="%s"/><parm name="AAUTHDATA" value="%s"/>
 </characteristic>
 <characteristic type="APPAUTH">
  <parm name="AAUTHLEVEL" value="APPSRV"/><parm name="AAUTHTYPE" value="DIGEST"/>
  <parm name="AAUTHNAME" value="%s"/><parm name="AAUTHSECRET" value="%s"/><parm name="AAUTHDATA" value="%s"/>
 </characteristic>
</characteristic>
<characteristic type="DMClient"><characteristic type="Provider"><characteristic type="Forest">
 <characteristic type="Poll">
  <parm name="PollOnLogin" value="true" datatype="boolean"/>
  <parm name="NumberOfFirstRetries" value="3" datatype="integer"/>
  <parm name="IntervalForFirstSetOfRetries" value="1" datatype="integer"/>
  <parm name="NumberOfSecondRetries" value="1" datatype="integer"/>
  <parm name="IntervalForSecondSetOfRetries" value="5" datatype="integer"/>
  <parm name="NumberOfRemainingScheduledRetries" value="0" datatype="integer"/>
  <parm name="IntervalForRemainingScheduledRetries" value="%s" datatype="integer"/>
 </characteristic>
</characteristic></characteristic></characteristic>
</wap-provisioningdoc>`, certificate(ca), store, certificate(leaf), escape(s.PublicURL+managementPath), app.NewSecret(24), app.NewSecret(12), escape(id), secret, app.NewSecret(12), strconv.Itoa(s.PollMinutes))
}
