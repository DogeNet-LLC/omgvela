package settings

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestProtectedOwner(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	p := filepath.Join(dir, "test.json")
	if e := Write(p, []byte("{}")); e != nil {
		t.Fatal(e)
	}
	user, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{dir, p} {
		sd, e := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.OWNER_SECURITY_INFORMATION)
		if e != nil {
			t.Fatal(e)
		}
		owner, _, e := sd.Owner()
		if e != nil || !owner.Equals(user.User.Sid) {
			t.Fatal("owner")
		}
		acl, _, e := sd.DACL()
		if e != nil || acl == nil || acl.AceCount != 1 {
			t.Fatal("permissions")
		}
		if e = check(path, path == dir); e != nil {
			t.Fatal(e)
		}
	}
}
