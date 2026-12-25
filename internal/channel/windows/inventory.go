package windows

import (
	"context"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"forestmdm/internal/core"
)

const (
	detail       = "./DevDetail/Ext/Microsoft/"
	deviceStatus = "./Vendor/MSFT/DeviceStatus/"
	networks     = deviceStatus + "NetworkIdentifiers"
)

var inventoryURIs = []string{
	"./DevInfo/Man", "./DevInfo/Mod", "./DevDetail/SwV",
	detail + "DeviceName", detail + "DNSComputerName", detail + "SMBIOSSerialNumber", detail + "OSPlatform", detail + "ProcessorArchitecture",
	detail + "TotalRAM", detail + "FreeStorage", detail + "TotalStorage",
	"./DevDetail/Ext/WLANMACAddress", "./DevDetail/Ext/WlanIPv4Address", "./DevDetail/Ext/WlanIPv6Address",
	deviceStatus + "OS/Edition", deviceStatus + "Battery/EstimatedChargeRemaining", deviceStatus + "Compliance/EncryptionCompliance",
	deviceStatus + "Firewall/Status", deviceStatus + "Antivirus/Status", deviceStatus + "SecureBootState",
	deviceStatus + "TPM/SpecificationVersion", deviceStatus + "TPM/ManufacturerIdTxt", deviceStatus + "TPM/ManufacturerVersion", networks,
}

// Each Get has its own status. A PC without a battery must still report
// unrelated properties. The next round resolves any dynamic adapter nodes.
func sendInventory(s *session, b *response, command string) {
	if command != "" {
		s.Refresh = append(s.Refresh, command)
	}
	if s.Attempted["inventory"] {
		return
	}
	s.Attempted["inventory"] = true
	for _, uri := range inventoryURIs {
		b.send(s, pending{Kind: "Get", URI: uri}, "", "")
	}
}

func adapters(v string) []string {
	var out []string
	for _, part := range strings.Split(v, "/") {
		mac, err := url.PathUnescape(part)
		if err != nil {
			continue
		}
		if _, err := net.ParseMAC(mac); err == nil && !slices.Contains(out, part) {
			out = append(out, part)
		}
		if len(out) >= 16 {
			break
		}
	}
	return out
}
func mb(v string) int64 {
	n, err := strconv.ParseUint(v, 10, 43)
	if err != nil {
		return 0
	}
	return int64(n) << 20
}

func (c *channel) inventory(ctx context.Context, device string, values map[string]string) error {
	get := func(path string) string { return strings.TrimSpace(values[path]) }
	f := core.Facts{Hostname: get(detail + "DNSComputerName"), OSVersion: get("./DevDetail/SwV"), Arch: get(detail + "ProcessorArchitecture"),
		MemoryBytes: mb(get(detail + "TotalRAM")), DiskFreeBytes: mb(get(detail + "FreeStorage")), DiskTotalBytes: mb(get(detail + "TotalStorage")), Extra: map[string]any{}}
	if f.Hostname == "" {
		f.Hostname = get(detail + "DeviceName")
	}
	edition := get(deviceStatus + "OS/Edition")
	if parts := strings.Split(f.OSVersion, "."); len(parts) >= 3 {
		f.OSBuild = parts[2]
		build, _ := strconv.Atoi(f.OSBuild)
		f.OSName = "Windows 10"
		if build >= 22000 {
			f.OSName = "Windows 11"
		}
		f.OSName = strings.TrimSpace(f.OSName + " " + edition)
	} else if edition != "" {
		f.OSName = "Windows " + edition
	}
	for uri, key := range map[string]string{detail + "OSPlatform": "windows_platform", deviceStatus + "OS/Edition": "windows_edition", deviceStatus + "Antivirus/Status": "windows_antivirus_status", deviceStatus + "TPM/SpecificationVersion": "windows_tpm_version", deviceStatus + "TPM/ManufacturerIdTxt": "windows_tpm_manufacturer", deviceStatus + "TPM/ManufacturerVersion": "windows_tpm_firmware"} {
		if v := get(uri); v != "" {
			f.Extra[key] = v
		}
	}
	if n, err := strconv.Atoi(get(deviceStatus + "Battery/EstimatedChargeRemaining")); err == nil && n >= 0 && n <= 100 {
		f.BatteryPercent = &n
	}
	if v, err := strconv.ParseBool(get(deviceStatus + "Compliance/EncryptionCompliance")); err == nil {
		f.DiskEncrypted = &v
	}
	switch v := get(deviceStatus + "SecureBootState"); v {
	case "1", "2":
		enabled := v == "1"
		f.SecureBoot = &enabled
	}
	switch v := get(deviceStatus + "Firewall/Status"); v {
	case "0", "1", "2", "3":
		enabled := v == "0"
		f.FirewallEnabled = &enabled
	}
	if v := get(deviceStatus + "Antivirus/Status"); v == "0" || v == "1" || v == "2" || v == "3" {
		f.Extra["windows_antivirus_enabled"] = v == "0"
	}
	addIP := func(value string) {
		for _, ip := range strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune(" ,;/", r) }) {
			if net.ParseIP(ip) != nil && !slices.Contains(f.IPAddresses, ip) {
				f.IPAddresses = append(f.IPAddresses, ip)
			}
		}
	}
	addMAC := func(value string) {
		if mac, err := net.ParseMAC(value); err == nil && !slices.Contains(f.MACAddresses, mac.String()) {
			f.MACAddresses = append(f.MACAddresses, mac.String())
		}
	}
	addMAC(get("./DevDetail/Ext/WLANMACAddress"))
	addIP(get("./DevDetail/Ext/WlanIPv4Address"))
	addIP(get("./DevDetail/Ext/WlanIPv6Address"))
	for _, part := range adapters(get(networks)) {
		mac, _ := url.PathUnescape(part)
		addMAC(mac)
		for _, suffix := range []string{"/IPAddressV4", "/IPAddressV6"} {
			addIP(get(networks + "/" + part + suffix))
		}
	}
	// Hardware fields live on Device, not Facts. Preserve earlier values
	// when a CSP is missing or reports an empty result.
	for col, uri := range map[string]string{"manufacturer": "./DevInfo/Man", "model": "./DevInfo/Mod", "serial": detail + "SMBIOSSerialNumber"} {
		if v := get(uri); v != "" {
			if _, err := c.a.Store.Exec(ctx, "UPDATE devices SET "+col+" = ? WHERE id = ?", v, device); err != nil {
				return err
			}
		}
	}
	return c.a.UpdateFacts(ctx, device, ID, f)
}
