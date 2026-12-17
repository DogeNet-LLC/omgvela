package core_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const internalPrefix = "github.com/DogeNet-LLC/omgvela/internal/"

// nonStandardDeps lists the non-standard-library packages that pkgs depend on,
// including pkgs themselves.
func nonStandardDeps(t *testing.T, pkgs ...string) []string {
	t.Helper()
	args := append([]string{"list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}"}, pkgs...)
	out, err := exec.Command("go", args...).CombinedOutput()
	if err != nil {
		t.Fatal(string(out), err)
	}
	return strings.Fields(string(out))
}

func TestSECDependencies(t *testing.T) {
	// i18n is checked on its own: it may not depend even on core or scrub.
	if got, want := nonStandardDeps(t, "../i18n"), []string{internalPrefix + "i18n"}; !reflect.DeepEqual(got, want) {
		t.Errorf("i18n non-standard deps = %v, want exactly %v", got, want)
	}
	for _, pkg := range nonStandardDeps(t, "../core", "../scrub") {
		if pkg != internalPrefix+"core" && pkg != internalPrefix+"scrub" {
			t.Error("core/scrub depend on", pkg)
		}
	}

	files, err := filepath.Glob("../*/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal(err)
	}
	// Dot imports would hide calls from the selector checks below; they are
	// allowed only where every call of the package is allowed anyway.
	dotAllowed := map[string]map[string]bool{
		"net":        {"dial": true},
		"crypto/tls": {"dial": true},
		"net/http":   {},
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, e := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if e != nil {
			t.Fatal(e)
		}
		pkg := f.Name.Name
		// local import name → import path, so renamed imports are still checked
		names := map[string]string{}
		for _, im := range f.Imports {
			ip, e := strconv.Unquote(im.Path.Value)
			if e != nil {
				t.Fatal(path, im.Path.Value, e)
			}
			local := ip[strings.LastIndexByte(ip, '/')+1:]
			if im.Name != nil {
				local = im.Name.Name
			}
			switch local {
			case ".":
				if allowed, watched := dotAllowed[ip]; watched && !allowed[pkg] {
					t.Error(path, "dot import of", ip)
				}
			case "_":
			default:
				names[local] = ip
			}

			if !strings.HasPrefix(ip, internalPrefix) {
				continue
			}
			dep := strings.TrimPrefix(ip, internalPrefix)
			if dep == "ipc" && pkg != "control" {
				t.Error(path, dep)
			}
			if (pkg == "cli" || pkg == "tui") && dep != "control" && dep != "i18n" {
				t.Error(path, dep)
			}
			switch dep {
			case "cli", "control", "tui", "service", "upgrade", "ipc", "doctor":
				switch pkg {
				case "proxy", "dial", "pool", "probe", "stats", "engine", "listen", "route":
					t.Error(path, dep)
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if pkg == "ipc" && x.Kind == token.STRING {
					if v, e := strconv.Unquote(x.Value); e == nil && strings.HasPrefix(v, "tcp") {
						t.Error(path, "non-local IPC")
					}
				}
			case *ast.Ident:
				if x.Name == "InsecureSkipVerify" {
					t.Error(path, x.Name)
				}
			case *ast.SelectorExpr:
				base, ok := x.X.(*ast.Ident)
				if !ok {
					return true
				}
				name := x.Sel.Name
				if pkg == "ipc" && strings.Contains(name, "TCP") {
					t.Error(path, name)
				}
				ip := names[base.Name]
				local := (pkg == "ipc" && (name == "DialUnix" || name == "Dialer")) || (pkg == "service" && name == "DialUnix")
				if !local && pkg != "dial" && (ip == "net" && strings.HasPrefix(name, "Dial") || ip == "crypto/tls" && (name == "Client" || strings.HasPrefix(name, "Dial"))) {
					t.Error(path, name)
				}
				if ip == "net/http" && (name == "Transport" && pkg != "pool" || name == "DefaultClient" || name == "DefaultTransport" || name == "Get" || name == "Post") {
					t.Error(path, name)
				}
			}
			return true
		})
	}
}
