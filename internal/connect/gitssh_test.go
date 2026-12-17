package connect

import (
	"bytes"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"scranton-branch-herdr/internal/office"
	"scranton-branch-herdr/internal/testsock"
)

const (
	zero40 = "0000000000000000000000000000000000000000"
	oidA   = "1111111111111111111111111111111111111111"
	oidB   = "2222222222222222222222222222222222222222"
)

func TestParseGitCommand(t *testing.T) {
	ok := []struct{ in, svc, repo, mode, op string }{
		{"git-upload-pack '/org/proj.git'", svcUploadPack, "org/proj", "read", ""},
		{"git-upload-pack 'org/proj'", svcUploadPack, "org/proj", "read", ""},
		{"git-upload-archive '/org/proj.git'", svcUploadArchive, "org/proj", "read", ""},
		{"git-receive-pack '/~/org/proj.git'", svcReceivePack, "org/proj", "write", ""},
		{"git-receive-pack '/team/sub/proj.git'", svcReceivePack, "team/sub/proj", "write", ""},
		{"git-lfs-authenticate 'org/proj.git' download", svcLFSAuth, "org/proj", "read", "download"},
		{"git-lfs-authenticate 'org/proj.git' upload", svcLFSAuth, "org/proj", "write", "upload"},
		{"git-lfs-transfer 'org/proj.git' upload", svcLFSTransfer, "org/proj", "write", "upload"},
		{"git-upload-pack /org/proj.git", svcUploadPack, "org/proj", "read", ""},
	}
	for _, c := range ok {
		g, err := ParseGitCommand(c.in)
		if err != nil {
			t.Errorf("%q: %v", c.in, err)
			continue
		}
		if g.Service != c.svc || g.Repo != c.repo || g.Mode != c.mode || g.Op != c.op {
			t.Errorf("%q: %+v", c.in, g)
		}
	}
	bad := []string{
		"", "ls", "sh -c id", "git-upload-pack", "git-upload-pack 'a/b' extra",
		"git-upload-pack 'a/../b'", "git-upload-pack '/../etc'", "git-upload-pack '-oProxyCommand=x'",
		"git-upload-pack '--help'", "git-upload-pack 'a/b;id'", "git-upload-pack 'a/b$(id)'", "git-upload-pack 'a/b`id`'",
		"git-upload-pack 'a\nb'", "git-upload-pack 'a/b' ; id", "git-upload-pack 'a/b'; id", "git-upload-pack 'it'\\''s/x'",
		"git-upload-pack 'a b/c'", "git-upload-pack 'a/*'", "git-receive-pack ''", "git-receive-pack '/'",
		"git-lfs-authenticate 'a/b'", "git-lfs-authenticate 'a/b' delete", "git-lfs-transfer 'a/b' download extra",
		"git upload-pack 'a/b'", "git-shell", "scp -t /tmp", "git-upload-pack 'a/b'  ", " git-upload-pack 'a/b'",
		"git-upload-pack 'a//b'", "git-upload-pack 'a/./b'", "git-upload-pack '~root/x'", "git-upload-pack 'a/b|c'",
	}
	for _, c := range bad {
		if g, err := ParseGitCommand(c); err == nil {
			t.Errorf("%q accepted: %+v", c, g)
		}
	}
	g, _ := ParseGitCommand("git-receive-pack '/org/proj.git'")
	if g.Remote() != "git-receive-pack '/org/proj.git'" {
		t.Errorf("remote: %q", g.Remote())
	}
}

func TestParseSSHArgs(t *testing.T) {
	in, err := ParseSSHArgs([]string{"-o", "SendEnv=GIT_PROTOCOL", "-p", "2222", "-4", "git@github.com", "git-upload-pack 'a/b.git'"})
	if err != nil || in.Host != "github.com" || in.User != "git" || in.Port != 2222 || !in.GitProto || in.Command != "git-upload-pack 'a/b.git'" {
		t.Errorf("%+v %v", in, err)
	}
	in, err = ParseSSHArgs([]string{"-l", "bob", "-p22", "-oBatchMode=yes", "--", "gitlab.example.org", "git-receive-pack 'x/y'"})
	if err != nil || in.User != "bob" || in.Host != "gitlab.example.org" || in.Port != 22 {
		t.Errorf("%+v %v", in, err)
	}
	if in, err = ParseSSHArgs([]string{"-G", "github.com"}); err != nil || !in.Probe {
		t.Errorf("probe: %+v %v", in, err)
	}
	bad := [][]string{
		{"-o", "ProxyCommand=sh", "h.com", "git-upload-pack 'a/b'"},
		{"-oStrictHostKeyChecking=no", "h.com", "git-upload-pack 'a/b'"},
		{"-o", "SendEnv=HOME", "h.com", "git-upload-pack 'a/b'"},
		{"-i", "/x", "h.com", "git-upload-pack 'a/b'"},
		{"-F", "/x", "h.com", "git-upload-pack 'a/b'"},
		{"-A", "h.com", "git-upload-pack 'a/b'"},
		{"-L", "1:2:3", "h.com", "git-upload-pack 'a/b'"},
		{"-J", "x", "h.com", "git-upload-pack 'a/b'"},
		{"-p", "99999", "h.com", "git-upload-pack 'a/b'"},
		{"-p", "x", "h.com", "git-upload-pack 'a/b'"},
		{"h.com"},
		{"h.com", "git-upload-pack 'a/b'", "extra"},
		{"-oProxyCommand=x@y", "git-upload-pack 'a/b'"},
		{"-x@h.com", "git-upload-pack 'a/b'"},
		{"bad host", "git-upload-pack 'a/b'"},
		{"h.com:22", "git-upload-pack 'a/b'"},
		{"[::1]", "git-upload-pack 'a/b'"},
		{"-l", "-oProxy", "h.com", "git-upload-pack 'a/b'"},
		{"u1@h.com", "-l", "u2", "git-upload-pack 'a/b'"},
	}
	for _, b := range bad {
		if in, err := ParseSSHArgs(b); err == nil {
			t.Errorf("%q accepted: %+v", b, in)
		}
	}
}

// Claude Code's native sandbox puts its own ssh in GIT_SSH_COMMAND; the
// `ssh` shim first in PATH gets its transport options and drops them.
func TestParseSSHArgsAsSSH(t *testing.T) {
	claude := []string{"-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "ProxyCommand=socat - PROXY:127.0.0.1:%h:%p,proxyport=3128,proxyauth=x:y",
		"-o", "SendEnv=GIT_PROTOCOL", "-p", "2222", "git@github.com", "git-upload-pack 'a/b.git'"}
	in, err := ParseSSHArgsAsSSH(claude)
	if err != nil || in.Host != "github.com" || in.User != "git" || in.Port != 2222 || !in.GitProto || in.Command != "git-upload-pack 'a/b.git'" {
		t.Errorf("%+v %v", in, err)
	}
	if _, err := ParseSSHArgs(claude); err == nil {
		t.Error("sb git-ssh itself still refuses ProxyCommand")
	}
	for _, b := range [][]string{
		{"-o", "SendEnv=HOME", "h.com", "git-upload-pack 'a/b'"},
		{"-oStrictHostKeyChecking=no", "h.com", "git-upload-pack 'a/b'"},
		{"-i", "/x", "h.com", "git-upload-pack 'a/b'"},
		{"-J", "x", "h.com", "git-upload-pack 'a/b'"},
	} {
		if in, err := ParseSSHArgsAsSSH(b); err == nil {
			t.Errorf("%q accepted: %+v", b, in)
		}
	}
	if AsSSHFlag != office.GitSSHAsSSHFlag {
		t.Errorf("AsSSHFlag %q, office's shim passes %q", AsSSHFlag, office.GitSSHAsSSHFlag)
	}
}

// ---- recorded pkt-line streams ----

func pkts(lines ...string) []byte {
	var b []byte
	for _, l := range lines {
		if l == "" {
			b = append(b, pktFlushLine...)
		} else {
			b = append(b, PktLine(l)...)
		}
	}
	return b
}

// advertV0 is a receive-pack advertisement (protocol v0) of a repo with main and sb/ann/x.
func advertV0() []byte {
	return pkts(
		oidA+" refs/heads/main\x00report-status delete-refs side-band-64k push-options object-format=sha1 agent=git/2.43\n",
		oidB+" refs/heads/sb/ann/x\n",
		"",
	)
}

func advertV1() []byte {
	return pkts("version 1\n", oidA+" refs/heads/main\x00report-status\n", "")
}

func pushCmds(cmds ...string) []byte {
	var lines []string
	for i, c := range cmds {
		if i == 0 {
			c += "\x00 report-status side-band-64k agent=git/2.43"
		}
		lines = append(lines, c)
	}
	return append(pkts(append(lines, "")...), []byte("PACK....binary\x00\x01pack data that is not pkt-lines")...)
}

func TestReadAdvert(t *testing.T) {
	for _, in := range [][]byte{advertV0(), advertV1()} {
		var out bytes.Buffer
		rest := append(append([]byte{}, in...), "PACKTAIL"...)
		r := bytes.NewReader(rest)
		adv, err := readAdvert(r, &out)
		if err != nil || adv["refs/heads/main"] != oidA {
			t.Fatalf("%v %v", adv, err)
		}
		if !bytes.Equal(out.Bytes(), in) {
			t.Errorf("advert not copied through verbatim")
		}
		if r.Len() != len("PACKTAIL") {
			t.Errorf("read past the flush: %d left", r.Len())
		}
	}
	// An empty repository.
	empty := pkts(zero40+" capabilities^{}\x00report-status\n", "")
	adv, err := readAdvert(bytes.NewReader(empty), io.Discard)
	if err != nil || len(adv) != 1 {
		t.Errorf("%v %v", adv, err)
	}
}

func TestParsePushCommands(t *testing.T) {
	stream := pushCmds(oidB+" "+oidA+" refs/heads/sb/ann/x", zero40+" "+oidA+" refs/tags/v1")
	r := bytes.NewReader(stream)
	cmds, raw, err := parsePushCommands(r)
	if err != nil || len(cmds) != 2 || cmds[0].Ref != "refs/heads/sb/ann/x" || cmds[1].Old != zero40 {
		t.Fatalf("%+v %v", cmds, err)
	}
	if !bytes.HasPrefix(stream, raw) || r.Len() != len("PACK....binary\x00\x01pack data that is not pkt-lines") {
		t.Errorf("raw prefix or position wrong (%d left)", r.Len())
	}
	// shallow lines first, then a command.
	cmds, _, err = parsePushCommands(bytes.NewReader(pkts("shallow "+oidA+"\n", oidA+" "+oidB+" refs/heads/x\x00caps\n", "")))
	if err != nil || len(cmds) != 1 {
		t.Errorf("%+v %v", cmds, err)
	}
	// Nothing to push: just a flush.
	if cmds, _, err = parsePushCommands(bytes.NewReader(pkts(""))); err != nil || len(cmds) != 0 {
		t.Errorf("%+v %v", cmds, err)
	}
	bad := map[string][]byte{
		"push cert":        pkts("push-cert\x00caps\n", "certificate version 0.1\n", ""),
		"garbage line":     pkts("hello world\n", ""),
		"short oid":        pkts("1111 2222 refs/heads/x\n", ""),
		"upper hex":        pkts(strings.ToUpper(oidA)[:0]+"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA "+oidB+" refs/heads/x\n", ""),
		"ref not under":    pkts(oidA+" "+oidB+" HEAD\n", ""),
		"dotdot":           pkts(oidA+" "+oidB+" refs/heads/../x\n", ""),
		"space in ref":     pkts(oidA+" "+oidB+" refs/heads/a b\n", ""),
		"extra field":      pkts(oidA+" "+oidB+" refs/heads/a b c\n", ""),
		"bad length":       []byte("zzzz"),
		"length too small": []byte("0003"),
		"truncated":        []byte("0050abc"),
		"eof no flush":     pkts(oidA + " " + oidB + " refs/heads/x\n"),
		"delim":            append(pkts(oidA+" "+oidB+" refs/heads/x\n"), []byte("0001")...),
		"mixed oid len":    pkts(oidA+" "+oidB+oidB[:24]+" refs/heads/x\n", ""),
	}
	for name, b := range bad {
		if cmds, _, err := parsePushCommands(bytes.NewReader(b)); err == nil {
			t.Errorf("%s accepted: %+v", name, cmds)
		}
	}
}

func rule(mode string, refs ...string) office.GitRule {
	return office.GitRule{Host: "github.com", Repo: "org/proj", Mode: mode, Refs: refs}
}

func TestCheckPush(t *testing.T) {
	adv := Advert{"refs/heads/main": oidA, "refs/heads/sb/ann/x": oidB}
	cases := []struct {
		name string
		r    office.GitRule
		cmds []PushCmd
		ok   bool
	}{
		{"own branch update", rule("write", "sb/<agent>/*"), []PushCmd{{oidB, oidA, "refs/heads/sb/ann/x"}}, true},
		{"own branch create", rule("write", "sb/<agent>/*"), []PushCmd{{zero40, oidA, "refs/heads/sb/ann/new"}}, true},
		{"other branch", rule("write", "sb/<agent>/*"), []PushCmd{{zero40, oidA, "refs/heads/feature"}}, false},
		{"other agent's", rule("write", "sb/<agent>/*"), []PushCmd{{zero40, oidA, "refs/heads/sb/bob/x"}}, false},
		{"main by default", rule("write"), []PushCmd{{oidA, oidB, "refs/heads/main"}}, false},
		{"main with glob *", rule("write", "*"), []PushCmd{{oidA, oidB, "refs/heads/main"}}, false},
		{"main allowed", office.GitRule{Host: "github.com", Repo: "org/proj", Mode: "write", AllowDefaultBranch: true}, []PushCmd{{oidA, oidB, "refs/heads/main"}}, true},
		{"any branch no refs", rule("write"), []PushCmd{{zero40, oidA, "refs/heads/feature"}}, true},
		{"tag no refs", rule("write"), []PushCmd{{zero40, oidA, "refs/tags/v1"}}, true},
		{"tag outside refs", rule("write", "sb/<agent>/*"), []PushCmd{{zero40, oidA, "refs/tags/v1"}}, false},
		{"full ref glob", rule("write", "refs/tags/*"), []PushCmd{{zero40, oidA, "refs/tags/v1"}}, true},
		{"notes ref no refs", rule("write"), []PushCmd{{zero40, oidA, "refs/notes/x"}}, false},
		{"delete denied", rule("write", "sb/<agent>/*"), []PushCmd{{oidB, zero40, "refs/heads/sb/ann/x"}}, false},
		{"delete allowed", office.GitRule{Host: "github.com", Repo: "org/proj", Mode: "write", Refs: []string{"sb/<agent>/*"}, AllowDelete: true}, []PushCmd{{oidB, zero40, "refs/heads/sb/ann/x"}}, true},
		{"delete main denied even with delete", office.GitRule{Host: "github.com", Repo: "org/proj", Mode: "write", AllowDelete: true}, []PushCmd{{oidA, zero40, "refs/heads/main"}}, false},
		{"one bad of two", rule("write", "sb/<agent>/*"), []PushCmd{{oidB, oidA, "refs/heads/sb/ann/x"}, {zero40, oidA, "refs/heads/zzz"}}, false},
		{"wrong old id", rule("write", "sb/<agent>/*"), []PushCmd{{oidA, oidB, "refs/heads/sb/ann/x"}}, false},
		{"old id for unadvertised ref", rule("write", "sb/<agent>/*"), []PushCmd{{oidA, oidB, "refs/heads/sb/ann/ghost"}}, false},
		{"create over existing", rule("write", "sb/<agent>/*"), []PushCmd{{zero40, oidB, "refs/heads/sb/ann/x"}}, false},
		{"no commands", rule("write"), nil, true},
	}
	for _, c := range cases {
		ok, why := CheckPush(c.r, "ann", c.cmds, adv)
		if ok != c.ok {
			t.Errorf("%s: ok=%v (%s)", c.name, ok, why)
		}
	}
}

// ---- the whole path with a fake ssh ----

func fakeSSH(t *testing.T, stdout []byte, exit string) (logf, inf string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell script ssh")
	}
	dir := testsock.Dir(t)
	logf, inf = filepath.Join(dir, "args"), filepath.Join(dir, "stdin")
	canned := filepath.Join(dir, "canned")
	if err := os.WriteFile(canned, stdout, 0o600); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"for a in \"$@\"; do printf '%s\\n' \"$a\"; done > " + logf + "\n" +
		"echo \"GIT_PROTOCOL=$GIT_PROTOCOL\" >> " + logf + "\n" +
		"echo \"SSH_AUTH_SOCK=$SSH_AUTH_SOCK\" >> " + logf + "\n" +
		"cat " + canned + "\n" +
		"echo fake ssh says hi >&2\n" +
		"cat > " + inf + "\n" +
		"exit " + exit + "\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SSH_AUTH_SOCK", "/the/humans/agent.sock")
	return
}

type gwLog struct {
	mu   sync.Mutex
	recs []map[string]any
}

func (l *gwLog) add(r map[string]any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	cp := map[string]any{}
	for k, v := range r {
		cp[k] = v
	}
	l.recs = append(l.recs, cp)
}

func (l *gwLog) find(kind string) map[string]any {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.recs) - 1; i >= 0; i-- {
		if l.recs[i]["kind"] == kind {
			return l.recs[i]
		}
	}
	return nil
}

func gateway(t *testing.T, rules ...office.GitRule) (sock string, g *GitSSH, lg *gwLog) {
	t.Helper()
	lg = &gwLog{}
	g = &GitSSH{
		Agent:   "ann",
		Enabled: func() bool { return true },
		Policy:  func() office.GitPolicy { return office.GitPolicy{Rules: rules} },
		Log:     lg.add,
	}
	sock = testsock.Path(t, "g.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go g.Serve(ln)
	return
}

func runShim(sock string, stdin []byte, proto string, args ...string) (code int, out, errOut string) {
	var o, e bytes.Buffer
	code = RunGitSSH(args, sock, bytes.NewReader(stdin), &o, &e, proto)
	return code, o.String(), e.String()
}

func TestGitSSHFetchEndToEnd(t *testing.T) {
	logf, inf := fakeSSH(t, []byte("0008NAK\n"), "0")
	sock, _, lg := gateway(t, rule("read"))
	code, out, errOut := runShim(sock, []byte("0009done\n"), "version=2", "-o", "SendEnv=GIT_PROTOCOL", "-p", "2222", "git@github.com", "git-upload-pack '/org/proj.git'")
	// Port 2222 is not covered by a port-22 rule.
	if code != 255 || !strings.Contains(errOut, "is for port 22, and this remote uses port 2222") || !strings.Contains(errOut, "sb access git allow ann github.com:org/proj read --port 2222") {
		t.Fatalf("port: %d %q", code, errOut)
	}
	code, out, errOut = runShim(sock, []byte("0009done\n"), "version=2", "-o", "SendEnv=GIT_PROTOCOL", "-4", "git@github.com", "git-upload-pack '/org/proj.git'")
	if code != 0 || out != "0008NAK\n" || !strings.Contains(errOut, "fake ssh says hi") {
		t.Fatalf("%d %q %q", code, out, errOut)
	}
	got, _ := os.ReadFile(inf)
	if string(got) != "0009done\n" {
		t.Errorf("stdin reached ssh as %q", got)
	}
	args, _ := os.ReadFile(logf)
	want := strings.Join([]string{"-T", "-o", "BatchMode=yes", "-o", "ForwardAgent=no", "-o", "ForwardX11=no", "-o", "ClearAllForwardings=yes",
		"-o", "PermitLocalCommand=no", "-o", "RequestTTY=no", "-o", "SendEnv=GIT_PROTOCOL", "-l", "git", "--", "github.com", "git-upload-pack '/org/proj.git'"}, "\n")
	if !strings.HasPrefix(string(args), want+"\n") {
		t.Errorf("ssh argv:\n%s", args)
	}
	if !strings.Contains(string(args), "GIT_PROTOCOL=version=2\n") {
		t.Errorf("GIT_PROTOCOL not passed:\n%s", args)
	}
	if r := lg.find("git-ssh"); r == nil || r["allowed"] != true || r["repo"] != "org/proj" || r["service"] != svcUploadPack {
		t.Errorf("log: %v", r)
	}
}

func TestGitSSHExitCodeAndNoProto(t *testing.T) {
	logf, _ := fakeSSH(t, nil, "7")
	sock, _, _ := gateway(t, rule("read"))
	code, _, _ := runShim(sock, nil, "version=2", "git@github.com", "git-upload-pack 'org/proj'")
	if code != 7 {
		t.Errorf("exit %d", code)
	}
	args, _ := os.ReadFile(logf)
	if strings.Contains(string(args), "SendEnv") || !strings.Contains(string(args), "GIT_PROTOCOL=\n") {
		t.Errorf("GIT_PROTOCOL leaked without SendEnv:\n%s", args)
	}
}

func TestGitSSHRefusals(t *testing.T) {
	logf, _ := fakeSSH(t, nil, "0")
	sock, g, lg := gateway(t, rule("read"), office.GitRule{Host: "gitlab.example.org", Repo: "team/*", Mode: "write", Refs: []string{"sb/<agent>/*"}})
	cases := []struct{ name, host, cmd, want string }{
		{"other repo", "github.com", "git-upload-pack 'org/other'", "not in the agent's git rules"},
		{"other host", "evil.com", "git-upload-pack 'org/proj'", "not in the agent's git rules"},
		{"write on read rule", "github.com", "git-receive-pack 'org/proj'", "allow only reading"},
		{"not git", "github.com", "sh -c 'id'", "git service"},
		{"dotdot", "github.com", "git-upload-pack 'org/../proj'", "repository"},
		{"glob does not cross levels", "gitlab.example.org", "git-upload-pack 'team/a/b'", "not in the agent's git rules"},
	}
	for _, c := range cases {
		code, out, e := runShim(sock, nil, "", "git@"+c.host, c.cmd)
		if code != 255 || out != "" || !strings.Contains(e, c.want) {
			t.Errorf("%s: %d %q %q", c.name, code, out, e)
		}
		if _, err := os.Stat(logf); err == nil {
			t.Fatalf("%s: ssh was run", c.name)
		}
	}
	if r := lg.find("git-ssh"); r == nil || r["allowed"] != false || r["why"] == "" {
		t.Errorf("log: %v", r)
	}
	// Switched off.
	g.Enabled = func() bool { return false }
	if code, _, e := runShim(sock, nil, "", "git@github.com", "git-upload-pack 'org/proj'"); code != 255 || !strings.Contains(e, "off for this agent") {
		t.Errorf("off: %d %q", code, e)
	}
	// Hand-made hellos are checked again by the supervisor.
	g.Enabled = func() bool { return true }
	for _, h := range []string{`{"v":1,"host":"github.com","command":"rm -rf /"}`, `{"v":1,"host":"-oProxyCommand=x","command":"git-upload-pack 'a/b'"}`, `{"v":1,"host":"github.com","user":"-x","command":"git-upload-pack 'org/proj'"}`, `{"v":2}`, `nonsense`,
		`{"v":1,"host":"github.com","command":"git-upload-pack 'org/proj'","git_protocol":"a;b"}`} {
		c, err := net.Dial("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		_ = writeFrame(c, frHello, []byte(h))
		var code int
		for {
			tp, p, err := readFrame(c)
			if err != nil {
				t.Errorf("%s: no exit frame", h)
				break
			}
			if tp == frExit {
				code = int(p[3])
				break
			}
		}
		c.Close()
		if code != 255 {
			t.Errorf("%s: exit %d", h, code)
		}
	}
	if _, err := os.Stat(logf); err == nil {
		t.Fatal("ssh was run for a bad hello")
	}
}

func TestGitSSHPeerRefused(t *testing.T) {
	fakeSSH(t, nil, "0")
	sock, g, lg := gateway(t, rule("read"))
	g.Peer = func(net.Conn) error { return os.ErrPermission }
	code, _, _ := runShim(sock, nil, "", "git@github.com", "git-upload-pack 'org/proj'")
	if code == 0 {
		t.Error("a refused peer got through")
	}
	if r := lg.find("git-ssh"); r == nil || !strings.Contains(r["why"].(string), "peer") {
		t.Errorf("log: %v", r)
	}
}

func TestGitSSHAsk(t *testing.T) {
	fakeSSH(t, []byte("0008NAK\n"), "0")
	sock, g, _ := gateway(t)
	asked := 0
	oncePending := false
	g.Once = func(host string, port int, repo, mode string) bool {
		if oncePending {
			oncePending = false
			return true
		}
		return false
	}
	// Answered "once": the ask leaves a one-time approval the gateway spends.
	g.Ask = func(host string, port int, repo, mode string) (bool, bool) {
		asked++
		oncePending = true
		return true, true
	}
	if code, out, e := runShim(sock, nil, "", "git@github.com", "git-upload-pack 'org/proj'"); code != 0 || out != "0008NAK\n" {
		t.Fatalf("once: %d %q %q", code, out, e)
	}
	// Declined and unanswered.
	g.Ask = func(string, int, string, string) (bool, bool) { return false, true }
	if code, _, e := runShim(sock, nil, "", "git@github.com", "git-upload-pack 'org/proj'"); code != 255 || !strings.Contains(e, "declined") {
		t.Errorf("decline: %d %q", code, e)
	}
	g.Ask = func(string, int, string, string) (bool, bool) { return false, false }
	if code, _, e := runShim(sock, nil, "", "git@github.com", "git-upload-pack 'org/proj'"); code != 255 || !strings.Contains(e, "not answered") {
		t.Errorf("unanswered: %d %q", code, e)
	}
	if asked != 1 {
		t.Errorf("asked %d", asked)
	}
}

func TestGitSSHPushEnforced(t *testing.T) {
	logf, inf := fakeSSH(t, advertV0(), "0")
	r := rule("write", "sb/<agent>/*")
	sock, _, lg := gateway(t, r)
	push := func(cmds ...string) (int, string, string) {
		_ = os.Remove(inf)
		return runShim(sock, pushCmds(cmds...), "", "git@github.com", "git-receive-pack '/org/proj.git'")
	}
	// An allowed push reaches ssh whole, advertisement reaches git whole.
	stream := pushCmds(oidB + " " + oidA + " refs/heads/sb/ann/x")
	code, out, e := runShim(sock, stream, "", "git@github.com", "git-receive-pack '/org/proj.git'")
	if code != 0 || out != string(advertV0()) {
		t.Fatalf("allowed push: %d %q %q", code, out, e)
	}
	if got, _ := os.ReadFile(inf); !bytes.Equal(got, stream) {
		t.Errorf("stdin to ssh differs (%d vs %d bytes)", len(got), len(stream))
	}
	if r := lg.find("git-push"); r == nil || r["allowed"] != true {
		t.Errorf("log: %v", r)
	}
	// Refused pushes: ssh got the advertisement request but never the commands or the pack.
	for name, c := range map[string]string{
		"main":       oidA + " " + oidB + " refs/heads/main",
		"outside":    zero40 + " " + oidA + " refs/heads/feature",
		"delete":     oidB + " " + zero40 + " refs/heads/sb/ann/x",
		"stale old":  oidA + " " + oidB + " refs/heads/sb/ann/x",
		"other tags": zero40 + " " + oidA + " refs/tags/v1",
	} {
		code, _, e := push(c)
		if code != 255 || !strings.Contains(e, "push refused") {
			t.Errorf("%s: %d %q", name, code, e)
		}
		if got, _ := os.ReadFile(inf); len(got) != 0 {
			t.Errorf("%s: %q reached ssh", name, got)
		}
	}
	// A signed push and an unreadable stream fail closed.
	for name, b := range map[string][]byte{"cert": pkts("push-cert\x00caps\n", ""), "garbage": []byte("this is not a pkt-line stream at all")} {
		code, _, e := runShim(sock, b, "", "git@github.com", "git-receive-pack '/org/proj.git'")
		if code != 255 || !strings.Contains(e, "push refused") {
			t.Errorf("%s: %d %q", name, code, e)
		}
		if got, _ := os.ReadFile(inf); len(got) != 0 {
			t.Errorf("%s: %q reached ssh", name, got)
		}
	}
	_ = logf
}

func TestShimOffAndProbe(t *testing.T) {
	var o, e bytes.Buffer
	if c := RunGitSSH([]string{"-G", "github.com"}, "", nil, &o, &e, ""); c != 0 || o.Len() != 0 {
		t.Errorf("probe: %d %q", c, o.String())
	}
	if c := RunGitSSH([]string{"git@github.com", "git-upload-pack 'a/b'"}, "", nil, &o, &e, ""); c != 255 || !strings.Contains(e.String(), "off for this agent") {
		t.Errorf("off: %d %q", c, e.String())
	}
}

// "always" to a write question: the push it lets through hands its refs to
// Remember (deletes left out); an LFS upload before it keeps the approval.
func TestGitSSHAlwaysLearnsPush(t *testing.T) {
	_, inf := fakeSSH(t, advertV0(), "0")
	sock, g, lg := gateway(t)
	pending, kept := false, 0
	var learned [][]string
	g.Always = func(host string, port int, repo string) bool {
		if pending {
			pending = false
			return true
		}
		return false
	}
	g.Keep = func(string, int, string) { pending, kept = true, kept+1 }
	g.Remember = func(host string, port int, repo string, refs []string) (office.GitRule, []string, error) {
		learned = append(learned, refs)
		r := office.GitRule{Host: host, Port: port, Repo: repo, Mode: "write", Refs: []string{"feature"}}
		return r, []string{"main"}, nil
	}
	g.Ask = func(string, int, string, string) (bool, bool) { pending = true; return true, true }
	// LFS first: allowed, the approval stays for the push.
	if code, _, e := runShim(sock, nil, "", "git@github.com", "git-lfs-authenticate 'org/proj' upload"); code != 0 {
		t.Fatalf("lfs: %d %q", code, e)
	}
	if kept != 1 || !pending || len(learned) != 0 {
		t.Fatalf("lfs: kept %d pending %v learned %v", kept, pending, learned)
	}
	_ = os.Remove(inf)
	stream := pushCmds(zero40+" "+oidA+" refs/heads/feature", oidB+" "+zero40+" refs/heads/sb/ann/x")
	code, _, e := runShim(sock, stream, "", "git@github.com", "git-receive-pack '/org/proj.git'")
	if len(learned) != 1 || strings.Join(learned[0], ",") != "refs/heads/feature" || !strings.Contains(e, "rule kept") || !strings.Contains(e, "main stays protected") {
		t.Fatalf("push: %d %q learned %v", code, e, learned)
	}
	if code != 255 || !strings.Contains(e, "deleting") {
		t.Errorf("the delete in it is still refused: %d %q", code, e)
	}
	if lg.find("git-rule-learned") == nil || pending {
		t.Error("not logged, or the approval not spent")
	}
}
