package csip

import (
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"
)

func cleanContactURI(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "<")
	if idx := strings.Index(s, ">"); idx >= 0 {
		s = s[:idx]
	}
	if idx := strings.Index(s, ";"); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func ParseExpiresHeader(req *sip.Request, defaultVal int) int {
	h := req.GetHeader("Expires")
	if h == nil {
		return defaultVal
	}
	v, err := strconv.Atoi(strings.TrimSpace(h.Value()))
	if err != nil {
		return defaultVal
	}
	return v
}

func ParseHostPort(addr string) (string, int, bool) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return "", 0, false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 {
		return "", 0, false
	}
	return host, port, true
}

func BuildRCSFileXML(fileURL, fileName, contentType string, size int64, until time.Time) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<file xmlns="urn:gsma:params:xml:ns:rcs:rcs:fthttp" xmlns:am="urn:gsma:params:xml:ns:rcs:rcs:rram">
<file-info type="file">
<file-size>%d</file-size>
<file-name>%s</file-name>
<content-type>%s</content-type>
<data url="%s" until="%s"/>
</file-info>
</file>`, size, fileName, contentType, fileURL, until.UTC().Format(time.RFC3339))
}
