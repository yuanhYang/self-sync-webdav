package dav

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"time"
)

var errPrecondition = errors.New("upload precondition failed")

func entityTag(info fs.FileInfo) string {
	if info == nil {
		return ""
	}
	return fmt.Sprintf(`"%x%x"`, info.ModTime().UnixNano(), info.Size())
}

func checkPutPreconditions(r *http.Request, info fs.FileInfo) error {
	tag := entityTag(info)
	if match := strings.Join(r.Header.Values("If-Match"), ","); match != "" {
		if !matchesTag(match, tag, false) {
			return errPrecondition
		}
	} else if since, err := http.ParseTime(r.Header.Get("If-Unmodified-Since")); err == nil && info != nil {
		if info.ModTime().Truncate(time.Second).After(since) {
			return errPrecondition
		}
	}
	if matchesTag(strings.Join(r.Header.Values("If-None-Match"), ","), tag, true) {
		return errPrecondition
	}
	return nil
}

func matchesTag(header, tag string, weak bool) bool {
	if tag == "" {
		return false
	}
	header = strings.TrimSpace(header)
	if header == "*" {
		return true
	}
	for header != "" {
		header = strings.TrimLeft(header, " \t,")
		var isWeak bool
		header, isWeak = strings.CutPrefix(header, "W/")
		if len(header) == 0 || header[0] != '"' {
			return false
		}
		end := strings.IndexByte(header[1:], '"')
		if end < 0 {
			return false
		}
		item := header[:end+2]
		header = strings.TrimLeft(header[end+2:], " \t")
		if header != "" && header[0] != ',' {
			return false
		}
		if item == tag && (weak || !isWeak) {
			return true
		}
	}
	return false
}
