package onvif

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"mockcam/internal/config"
)

var (
	osdPositions = []string{"UpperLeft", "UpperRight", "LowerLeft", "LowerRight", "Custom"}
	osdTextTypes = []string{"Plain", "Date", "Time", "DateAndTime"}
)

func osdXML(elem string, o config.OSD) string {
	var b strings.Builder
	fmt.Fprintf(&b, `<%s token="%s"><tt:VideoSourceConfigurationToken>%s</tt:VideoSourceConfigurationToken><tt:Type>Text</tt:Type><tt:Position><tt:Type>%s</tt:Type>`,
		elem, xmlEscape(o.Token), xmlEscape(o.VideoSource), o.Position)
	if o.Position == "Custom" {
		fmt.Fprintf(&b, `<tt:Pos x="%g" y="%g"/>`, o.X, o.Y)
	}
	fmt.Fprintf(&b, `</tt:Position><tt:TextString><tt:Type>%s</tt:Type>`, o.TextType)
	if o.TextType == "Date" || o.TextType == "DateAndTime" {
		b.WriteString(`<tt:DateFormat>yyyy-MM-dd</tt:DateFormat>`)
	}
	if o.TextType == "Time" || o.TextType == "DateAndTime" {
		b.WriteString(`<tt:TimeFormat>HH:mm:ss</tt:TimeFormat>`)
	}
	if o.FontSize > 0 {
		fmt.Fprintf(&b, `<tt:FontSize>%d</tt:FontSize>`, o.FontSize)
	}
	if o.TextType == "Plain" {
		fmt.Fprintf(&b, `<tt:PlainText>%s</tt:PlainText>`, xmlEscape(o.Text))
	}
	fmt.Fprintf(&b, `</tt:TextString></%s>`, elem)
	return b.String()
}

// parseOSD validates the OSD element of CreateOSD / SetOSD.
func parseOSD(cfg config.Config, n *node) (config.OSD, error) {
	o := config.OSD{
		Token:       n.attr("token"),
		VideoSource: n.str("VideoSourceConfigurationToken"),
		Position:    n.str("Position", "Type"),
		TextType:    n.str("TextString", "Type"),
		Text:        n.str("TextString", "PlainText"),
	}
	invalid := func(reason string) error { return senderFault("ter:InvalidArgVal", reason) }
	if _, ok := cfg.ConfigOwner("VSC_", o.VideoSource); !ok {
		return o, noConfig(o.VideoSource)
	}
	if n.str("Type") != "Text" {
		return o, invalid("Only text OSDs are supported")
	}
	if !slices.Contains(osdPositions, o.Position) {
		return o, invalid("Unsupported position: " + o.Position)
	}
	if !slices.Contains(osdTextTypes, o.TextType) {
		return o, invalid("Unsupported text type: " + o.TextType)
	}
	if pos := n.child("Position", "Pos"); pos != nil {
		o.X, _ = strconv.ParseFloat(pos.attr("x"), 64)
		o.Y, _ = strconv.ParseFloat(pos.attr("y"), 64)
		if !(o.X >= -1 && o.X <= 1 && o.Y >= -1 && o.Y <= 1) {
			return o, invalid("Position must be within -1..1")
		}
	}
	if size, ok := n.num("TextString", "FontSize"); ok {
		if !(size >= 8 && size <= 96) {
			return o, invalid("FontSize must be within 8..96")
		}
		o.FontSize = int(size)
	}
	if len(o.Text) > 128 {
		return o, invalid("Text is too long")
	}
	return o, nil
}

func (s *Server) osd(cfg config.Config, action string, req *node) (string, error) {
	list := cfg.ONVIF.OSDs
	find := func(token string) int {
		return slices.IndexFunc(list, func(o config.OSD) bool { return o.Token == token })
	}
	store := func(next []config.OSD) error {
		if err := s.cfgMgr.UpdateONVIF(func(c *config.Config) { c.ONVIF.OSDs = next }); err != nil {
			return err
		}
		s.backend.ApplyPicture()
		return nil
	}
	noOSD := senderFault("ter:InvalidArgVal/ter:NoConfig", "The requested OSD does not exist")

	switch action {
	case "GetOSDs":
		token, source := req.str("OSDToken"), req.str("ConfigurationToken")
		if token != "" && find(token) < 0 {
			return "", noOSD
		}
		var b strings.Builder
		for _, o := range list {
			if (token == "" || o.Token == token) && (source == "" || o.VideoSource == source) {
				b.WriteString(osdXML("tr2:OSDs", o))
			}
		}
		return response2(action, b.String()), nil

	case "CreateOSD":
		o, err := parseOSD(cfg, req.child("OSD"))
		if err != nil {
			return "", err
		}
		if len(list) >= maxOSDs {
			return "", senderFault("ter:Action/ter:MaxOSDs", "The maximum number of OSDs has been reached")
		}
		for i := 1; ; i++ {
			if o.Token = "OSD_" + strconv.Itoa(i); find(o.Token) < 0 {
				break
			}
		}
		if err := store(append(slices.Clone(list), o)); err != nil {
			return "", err
		}
		return response2(action, "<tr2:OSDToken>"+o.Token+"</tr2:OSDToken>"), nil

	case "SetOSD":
		o, err := parseOSD(cfg, req.child("OSD"))
		if err != nil {
			return "", err
		}
		i := find(o.Token)
		if i < 0 {
			return "", noOSD
		}
		next := slices.Clone(list)
		next[i] = o
		return response2(action, ""), store(next)

	case "DeleteOSD":
		i := find(req.str("OSDToken"))
		if i < 0 {
			return "", noOSD
		}
		return response2(action, ""), store(slices.Delete(slices.Clone(list), i, i+1))

	default: // GetOSDOptions
		var b strings.Builder
		fmt.Fprintf(&b, `<tr2:OSDOptions><tt:MaximumNumberOfOSDs Total="%[1]d" PlainText="%[1]d" Date="%[1]d" Time="%[1]d" DateAndTime="%[1]d"/><tt:Type>Text</tt:Type>`, maxOSDs)
		for _, p := range osdPositions {
			b.WriteString("<tt:PositionOption>" + p + "</tt:PositionOption>")
		}
		b.WriteString("<tt:TextOption>")
		for _, t := range osdTextTypes {
			b.WriteString("<tt:Type>" + t + "</tt:Type>")
		}
		b.WriteString(`<tt:FontSizeRange><tt:Min>8</tt:Min><tt:Max>96</tt:Max></tt:FontSizeRange><tt:DateFormat>yyyy-MM-dd</tt:DateFormat><tt:TimeFormat>HH:mm:ss</tt:TimeFormat></tt:TextOption></tr2:OSDOptions>`)
		return response2(action, b.String()), nil
	}
}
