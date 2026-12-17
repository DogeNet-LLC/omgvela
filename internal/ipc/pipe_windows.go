package ipc

import (
	"context"
	"net"
	"os"
	"strconv"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"github.com/DogeNet-LLC/omgvela/internal/paths"
	"github.com/DogeNet-LLC/omgvela/internal/settings"
)

func pipe(test bool) (string, *windows.SID, error) {
	u, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return "", nil, e
	}
	path := `\\.\pipe\omgvela-` + u.User.Sid.String()
	if test {
		path += "-check-" + strconv.Itoa(os.Getpid())
	}
	return path, u.User.Sid, nil
}

func bind(_ paths.Paths, test bool) (net.Listener, error) {
	path, id, e := pipe(test)
	if e != nil {
		return nil, e
	}
	return winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: "O:" + id.String() + "D:P(A;;GA;;;" + id.String() + ")"})
}

func peer(net.Conn, bool) bool { return true } // ListenPipe enforces the DACL and rejects remote connections.
func dial(ctx context.Context, _ paths.Paths, test bool) (net.Conn, error) {
	path, id, e := pipe(test)
	if e != nil {
		return nil, e
	}
	c, e := winio.DialPipeAccessImpLevel(ctx, path, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification)
	if e != nil {
		return nil, e
	}
	f, ok := c.(interface{ Fd() uintptr })
	if ok {
		sd, e := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
		if e == nil {
			owner, _, e := sd.Owner()
			if e == nil && owner.Equals(id) {
				return c, nil
			}
		}
	}
	c.Close()
	return nil, settings.ErrPermissions
}
