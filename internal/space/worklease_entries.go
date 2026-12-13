package space

import (
	"crypto/sha256"
	"strings"
)

type workLeaseEntryKind uint8

const (
	workLeaseEntryInvalid workLeaseEntryKind = iota
	workLeaseEntryLease
	workLeaseEntryLock
	workLeaseEntryTemporary
)

func classifyWorkLeaseEntry(name string) (string, workLeaseEntryKind) {
	if key, ok := canonicalWorkLeaseName(name); ok {
		return key, workLeaseEntryLease
	}
	if strings.HasSuffix(name, ".lock") {
		if _, ok := canonicalWorkLeaseName(strings.TrimSuffix(name, ".lock")); ok {
			return "", workLeaseEntryLock
		}
	}
	const temporaryMarker = ".tmp-"
	if marker := strings.LastIndex(name, temporaryMarker); marker >= 0 {
		base, token := name[:marker], name[marker+len(temporaryMarker):]
		if _, ok := canonicalWorkLeaseName(base); ok && len(token) == 32 && isLowerHex(token) {
			return "", workLeaseEntryTemporary
		}
	}
	return "", workLeaseEntryInvalid
}

func canonicalWorkLeaseName(name string) (string, bool) {
	if len(name) != sha256.Size*2+len(".json") || !strings.HasSuffix(name, ".json") {
		return "", false
	}
	hexPart := strings.TrimSuffix(name, ".json")
	if !isLowerHex(hexPart) {
		return "", false
	}
	return "sha256:" + hexPart, true
}

func isLowerHex(value string) bool {
	for _, character := range []byte(value) {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return false
		}
	}
	return true
}
