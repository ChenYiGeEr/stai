package applyfixes

import (
	"errors"
	"reflect"
	"testing"
)

func TestParseUnified(t *testing.T) {
	cases := []struct {
		name    string
		patch   string
		paths   []string
		bad     string
		badPath string
		notDiff bool
	}{
		{
			name: "modify",
			patch: "" +
				"diff --git a/keep.txt b/keep.txt\n" +
				"--- a/keep.txt\n" +
				"+++ b/keep.txt\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			paths: []string{"keep.txt"},
		},
		{
			name: "deletion line is not a header",
			patch: "" +
				"diff --git a/keep.txt b/keep.txt\n" +
				"--- a/keep.txt\n" +
				"+++ b/keep.txt\n" +
				"@@ -1 +1 @@\n" +
				"--- keep\n" +
				"+KEEP\n",
			paths: []string{"keep.txt"},
		},
		{
			name: "quoted space",
			patch: "" +
				"diff --git \"a/my file.txt\" \"b/my file.txt\"\n" +
				"--- \"a/my file.txt\"\n" +
				"+++ \"b/my file.txt\"\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			paths: []string{"my file.txt"},
		},
		{
			name: "octal space",
			patch: "" +
				"diff --git \"a/foo\\040bar.txt\" \"b/foo\\040bar.txt\"\n" +
				"--- \"a/foo\\040bar.txt\"\n" +
				"+++ \"b/foo\\040bar.txt\"\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			paths: []string{"foo bar.txt"},
		},
		{
			name: "new file",
			patch: "" +
				"diff --git a/new.txt b/new.txt\n" +
				"new file mode 100644\n" +
				"--- /dev/null\n" +
				"+++ b/new.txt\n" +
				"@@ -0,0 +1 @@\n" +
				"+hi\n",
			paths: []string{"new.txt"},
		},
		{
			name: "two files",
			patch: "" +
				"diff --git a/a.txt b/a.txt\n" +
				"--- a/a.txt\n" +
				"+++ b/a.txt\n" +
				"@@ -1 +1 @@\n" +
				"-a\n" +
				"+A\n" +
				"diff --git a/b.txt b/b.txt\n" +
				"--- a/b.txt\n" +
				"+++ b/b.txt\n" +
				"@@ -1 +1 @@\n" +
				"-b\n" +
				"+B\n",
			paths: []string{"a.txt", "b.txt"},
		},
		{
			name: "absolute",
			patch: "" +
				"diff --git a/keep.txt b/keep.txt\n" +
				"--- a/keep.txt\n" +
				"+++ /tmp/pwned\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			bad:     badOutside,
			badPath: "/tmp/pwned",
		},
		{
			name: "dotdot",
			patch: "" +
				"diff --git a/../../etc/passwd b/../../etc/passwd\n" +
				"--- a/../../etc/passwd\n" +
				"+++ b/../../etc/passwd\n" +
				"@@ -0,0 +1 @@\n" +
				"+x\n",
			bad:     badOutside,
			badPath: "a/../../etc/passwd",
		},
		{
			name: "rename outside",
			patch: "" +
				"diff --git a/keep.txt b/keep.txt\n" +
				"rename from keep.txt\n" +
				"rename to ../out.txt\n" +
				"--- a/keep.txt\n" +
				"+++ b/keep.txt\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			bad:     badOutside,
			badPath: "../out.txt",
		},
		{
			name:    "sentence",
			patch:   "fix the nil check\n",
			notDiff: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseUnified(tc.patch)
			if tc.notDiff {
				if !errors.Is(err, errNotDiff) {
					t.Fatalf("err = %v, want not a diff", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.badKind != tc.bad || got.badPath != tc.badPath {
				t.Fatalf("bad = %q %q, want %q %q", got.badKind, got.badPath, tc.bad, tc.badPath)
			}
			if tc.bad == "" && !reflect.DeepEqual(got.paths, tc.paths) {
				t.Fatalf("paths = %#v, want %#v", got.paths, tc.paths)
			}
		})
	}
}
