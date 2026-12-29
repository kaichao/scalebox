package vpath

import (
	"os"
	"strings"
	"unicode"
)

const (
	pathRecordPrefix = "vpath:path:"
	freeGBPrefix     = "vpath:free-gb:"
	maxKeyBytes      = 1024
)

// lookupEnv is a seam for tests.
var lookupEnv = os.LookupEnv

func validateKey(key string) error {
	if key == "" {
		return errf(ErrInvalidKey, "key is empty")
	}
	if len(key) > maxKeyBytes {
		return errf(ErrInvalidKey, "key length %d exceeds %d bytes", len(key), maxKeyBytes)
	}
	if strings.HasPrefix(key, "/") || strings.HasSuffix(key, "/") {
		return errf(ErrInvalidKey, "key %q must not start or end with '/'", key)
	}
	if strings.IndexFunc(key, unicode.IsControl) >= 0 {
		return errf(ErrInvalidKey, "key %q contains control characters", key)
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == "" {
			return errf(ErrInvalidKey, "key %q contains an empty path segment", key)
		}
		if seg == "." || seg == ".." {
			return errf(ErrInvalidKey, "key %q contains a %q segment", key, seg)
		}
	}
	return nil
}

func joinRootKey(root, key string) string {
	return root + "/" + key
}

func pathRecordName(vpathName, key string) string {
	return pathRecordPrefix + vpathName + ":" + key
}

func pathRecordPrefixForVpath(vpathName string) string {
	return pathRecordPrefix + vpathName + ":"
}

func parsePathRecordName(name string) (vpathName, key string, ok bool) {
	parts := strings.SplitN(name, ":", 4)
	if len(parts) != 4 || parts[0] != "vpath" || parts[1] != "path" {
		return "", "", false
	}
	if parts[2] == "" || parts[3] == "" {
		return "", "", false
	}
	return parts[2], parts[3], true
}

func semaPrefixForPool(poolName string) string {
	return freeGBPrefix + poolName + ":"
}

func semaNameForMember(poolName, memberRoot string) string {
	return semaPrefixForPool(poolName) + memberRoot
}

func validateMountDir(dir string) error {
	if dir == "" {
		return errf(ErrConfig, "mount dir is empty")
	}
	if hasControl(dir) {
		return errf(ErrConfig, "mount dir %q contains control characters", dir)
	}
	if !strings.HasPrefix(dir, "/") {
		return errf(ErrConfig, "mount dir %q must be absolute", dir)
	}
	if strings.HasSuffix(dir, "/") && dir != "/" {
		return errf(ErrConfig, "mount dir %q must not have a trailing slash", dir)
	}
	if pathClean(dir) != dir {
		return errf(ErrConfig, "mount dir %q is not normalized", dir)
	}
	return nil
}
