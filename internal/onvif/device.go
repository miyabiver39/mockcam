package onvif

import (
	"fmt"

	"mockcam/internal/config"
)

// DeviceHandler handles ONVIF Device service SOAP requests.
type DeviceHandler struct {
	cfgMgr *config.Manager
}

// NewDeviceHandler creates a new DeviceHandler.
func NewDeviceHandler(cfgMgr *config.Manager) *DeviceHandler {
	return &DeviceHandler{cfgMgr: cfgMgr}
}

// HandleGetDeviceInformation generates response for GetDeviceInformation.
func (h *DeviceHandler) HandleGetDeviceInformation() string {
	cfg := h.cfgMgr.Get()
	info := cfg.Server.DeviceInfo

	return fmt.Sprintf(`
		<tds:GetDeviceInformationResponse xmlns:tds="%s">
			<tds:Manufacturer>%s</tds:Manufacturer>
			<tds:Model>%s</tds:Model>
			<tds:FirmwareVersion>%s</tds:FirmwareVersion>
			<tds:SerialNumber>%s</tds:SerialNumber>
			<tds:HardwareId>%s</tds:HardwareId>
		</tds:GetDeviceInformationResponse>`,
		NamespaceDeviceWSDL,
		xmlEscape(info.Manufacturer),
		xmlEscape(info.Model),
		xmlEscape(info.FirmwareVersion),
		xmlEscape(info.SerialNumber),
		xmlEscape(info.HardwareID),
	)
}
