package apple

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/micromdm/plist"

	"forestmdm/internal/app"
	"forestmdm/internal/core"
)

const (
	deviceInfo   = "DeviceInformation"
	securityInfo = "SecurityInfo"
	appList      = "InstalledApplicationList"
)

func (s *deviceState) refresh() {
	s.Inventory = []string{deviceInfo, securityInfo, appList}
	s.NextInventory = time.Now().Add(24 * time.Hour)
	s.NextWake = time.Now().Add(30 * time.Minute)
}

func inventoryCommand(kind string) dict {
	v := dict{"RequestType": kind}
	if kind == deviceInfo {
		v["Queries"] = []string{"SerialNumber", "DeviceName", "ProductName", "Model", "ModelName", "OSVersion", "BuildVersion", "IsSupervised", "BatteryLevel", "DeviceCapacity", "AvailableDeviceCapacity", "IMEI", "PhoneNumber", "ServiceSubscriptions", "WiFiMAC", "BluetoothMAC", "EthernetMAC"}
	}
	return v
}

type deviceResponse struct {
	DeviceName, ProductName, Model, ModelName, SerialNumber, OSVersion, BuildVersion string
	WiFiMAC, BluetoothMAC, EthernetMAC, IMEI, PhoneNumber                            string
	DeviceCapacity, AvailableDeviceCapacity                                          float64
	BatteryLevel                                                                     *float64
	IsSupervised                                                                     *bool
	ServiceSubscriptions                                                             []struct{ IMEI, PhoneNumber string }
}

type securityResponse struct {
	PasscodePresent, FDE_Enabled *bool
	FirewallSettings             struct{ FirewallEnabled *bool }
}

type application struct{ Name, ShortVersion, Version, Identifier string }

func (c *channel) inventory(ctx context.Context, d *core.Device, kind string, raw []byte) error {
	var resp struct {
		QueryResponses           *deviceResponse
		SecurityInfo             *securityResponse
		InstalledApplicationList *[]application
	}
	if err := plist.Unmarshal(raw, &resp); err != nil {
		return err
	}
	switch kind {
	case deviceInfo:
		q := resp.QueryResponses
		if q == nil {
			return errors.New("missing device information")
		}
		model := identity{ProductName: q.ProductName, ModelName: q.ModelName, Model: q.Model}
		if q.ProductName != "" || q.ModelName != "" {
			d.Platform = model.platform()
		}
		d.Serial = first(q.SerialNumber, d.Serial)
		d.Model = first(q.ModelName, q.ProductName, q.Model, d.Model)
		if err := c.a.Store.SaveDevice(ctx, c.a.Store, d); err != nil {
			return err
		}
		unit := 1e9
		if d.Platform == core.MacOS && q.OSVersion != "" && app.CompareVersions(q.OSVersion, "12") < 0 {
			unit = 1 << 30
		}
		f := core.Facts{Hostname: q.DeviceName, OSName: map[core.Platform]string{core.MacOS: "macOS", core.IOS: "iOS", core.IPadOS: "iPadOS", core.TVOS: "tvOS"}[d.Platform],
			OSBuild: q.BuildVersion, OSVersion: q.OSVersion, Supervised: q.IsSupervised, IMEI: q.IMEI, PhoneNumber: q.PhoneNumber,
			DiskTotalBytes: int64(q.DeviceCapacity * unit), DiskFreeBytes: int64(q.AvailableDeviceCapacity * unit)}
		for _, sim := range q.ServiceSubscriptions {
			f.IMEI = first(f.IMEI, sim.IMEI)
			f.PhoneNumber = first(f.PhoneNumber, sim.PhoneNumber)
		}
		for _, mac := range []string{q.WiFiMAC, q.BluetoothMAC, q.EthernetMAC} {
			if mac != "" {
				f.MACAddresses = append(f.MACAddresses, mac)
			}
		}
		if b := q.BatteryLevel; b != nil && *b >= 0 && *b <= 1 {
			pct := int(math.Round(*b * 100))
			f.BatteryPercent = &pct
		}
		return c.a.UpdateFacts(ctx, d.ID, ID, f)
	case securityInfo:
		q := resp.SecurityInfo
		if q == nil {
			return errors.New("missing security information")
		}
		return c.a.UpdateFacts(ctx, d.ID, ID, core.Facts{PasscodeSet: q.PasscodePresent, DiskEncrypted: q.FDE_Enabled, FirewallEnabled: q.FirewallSettings.FirewallEnabled})
	case appList:
		if resp.InstalledApplicationList == nil {
			return errors.New("missing app list")
		}
		var list []core.Software
		for _, item := range *resp.InstalledApplicationList {
			list = append(list, core.Software{Name: first(item.Name, item.Identifier), BundleID: item.Identifier, Version: first(item.ShortVersion, item.Version), Source: "app"})
		}
		return c.a.Store.ReplaceSoftware(ctx, d.ID, list)
	}
	return errors.New("unknown inventory query")
}
