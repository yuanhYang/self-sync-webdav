package dav

import (
	"errors"
	"io/fs"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestPutUsesAllConditionalHeaderLines(t *testing.T) {
	info, err := fs.Stat(fstest.MapFS{"attachment": &fstest.MapFile{Data: []byte("test")}}, "attachment")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		header, second string
		want           error
	}{
		{"If-Match", entityTag(info), nil},
		{"If-None-Match", "W/" + entityTag(info), errPrecondition},
		{"If-Match", "W/" + entityTag(info), errPrecondition},
		{"If-Match", `"x,*,y"`, errPrecondition},
	} {
		r := httptest.NewRequest("PUT", "/", nil)
		r.Header.Add(tc.header, `"other,tag"`)
		r.Header.Add(tc.header, tc.second)
		if got := checkPutPreconditions(r, info); !errors.Is(got, tc.want) {
			t.Errorf("%s %s: got %v, want %v", tc.header, tc.second, got, tc.want)
		}
	}
}
