package guard

// Ported from test/tool-guard.test.cjs. Not ported: "through the real hook
// server" (needs HiveManager and HookServer, Electron-side).

import (
	"strings"
	"testing"
)

func winPolicy() Policy {
	return Policy{Cwd: `C:\work\shop`, Roots: []string{`C:\work\shop`, `G:\office\hive`, `C:\Temp`}, Git: true, Contained: true}
}

func bashWin(command string, p Policy) *Verdict {
	return Check("Bash", cmdIn(command), p, `C:\Users\me`, "")
}

func TestPathSpellingsFoldTogether(t *testing.T) {
	if got := NormPath(strings.TrimSpace(`C:\Work\Shop\ `)); got != "/c/work/shop" {
		t.Errorf("NormPath C:\\Work\\Shop\\ = %q", got)
	}
	if got := NormPath("/mnt/c/work/shop"); got != "/c/work/shop" {
		t.Errorf("NormPath /mnt/c = %q", got)
	}
	if got := NormPath("/c/work/shop/../x"); got != "/c/work/x" {
		t.Errorf("NormPath .. = %q", got)
	}
	if !Within("/c/WORK/shop/src/a.ts", `C:\work\shop`) {
		t.Error("within case-insensitive drive")
	}
	if Within(`C:\work\shopping`, `C:\work\shop`) {
		t.Error("shopping is not inside shop")
	}
}

func TestGitOffRefusedHoweverSpelled(t *testing.T) {
	WIN := winPolicy()
	p := with(WIN, func(p *Policy) { p.Git = false })
	for _, c := range []string{"git status", "cd src && git commit -m x", "GIT_DIR=x git log", `"C:\Program Files\Git\bin\git.exe" push`, "echo hi; git push", "ls | git hash-object --stdin"} {
		wantDeny(t, bashWin(c, p), c)
	}
	wantAllow(t, bashWin("echo git is great", p), "echo git is great")
	wantAllow(t, bashWin("npm test", p), "npm test")
	wantAllow(t, Check("PowerShell", cmdIn("git status"), WIN, "", ""), "git on: allowed")
	wantDeny(t, Check("PowerShell", cmdIn("git status"), p, "", ""), "PowerShell git status, git off")
}

func TestContainedFileToolsWriteOnlyInside(t *testing.T) {
	WIN := winPolicy()
	wantAllow(t, Check("Write", m("file_path", `C:\work\shop\a.ts`), WIN, "", ""), "inside")
	wantAllow(t, Check("Edit", m("file_path", "src/a.ts"), WIN, "", ""), "relative to cwd")
	wantAllow(t, Check("Write", m("file_path", "G:/office/hive/agents/jim/outbox/m.json"), WIN, "", ""), "hive")
	wantDeny(t, Check("Write", m("file_path", `C:\Users\me\.bashrc`), WIN, "", ""), ".bashrc")
	wantDeny(t, Check("Edit", m("file_path", `..\other\a.ts`), WIN, "", ""), "escapes with ..")
	wantDeny(t, Check("write", m("filePath", `D:\x.txt`), WIN, "", ""), "OpenCode spelling")
	wantAllow(t, Check("Read", m("file_path", `D:\x.txt`), WIN, "", ""), "reading elsewhere is fine")
}

func TestContainedShellMayNotLeave(t *testing.T) {
	WIN := winPolicy()
	for _, c := range []string{`cd D:\other && npm i`, "cd .. && rm -rf shop", `echo x > C:\Users\me\a.txt`, "rm -rf /c/Users/me", `Remove-Item -Recurse D:\data`, "mv a.ts ../elsewhere/", `cp src/a.ts D:\backup\`, `git -C D:\other status`, `Set-Location ~\Desktop`, "echo hi >> ~/notes.md"} {
		wantDeny(t, bashWin(c, WIN), c)
	}
	for _, c := range []string{"npm test 2>&1", `cat D:\other\README.md`, `cp D:\other\seed.json ./fixtures/`, "ls /c/Users", "rm -rf node_modules", "echo x > /dev/null", "cd src && npm run build > out.log", `echo x > C:\Temp\scratch.txt`, `node -e "1>2"`} {
		wantAllow(t, bashWin(c, WIN), c)
	}
}

func TestLetOutNoFenceGitRuleStays(t *testing.T) {
	free := with(winPolicy(), func(p *Policy) { p.Contained = false })
	wantAllow(t, Check("Write", m("file_path", `D:\x.txt`), free, "", ""), "write anywhere")
	wantAllow(t, bashWin(`cd D:\other`, free), "cd anywhere")
	wantDeny(t, bashWin("git push", with(free, func(p *Policy) { p.Git = false })), "git off still applies")
}

func TestSplitOnSeparatorsNotInQuotesOr2to1(t *testing.T) {
	got := SplitCommands(`a "b && c" && d 2>&1 | e`)
	want := [][]string{{"a", "b && c"}, {"d", "2>&1"}, {"e"}}
	if len(got) != len(want) {
		t.Fatalf("got %q", got)
	}
	for i := range want {
		wantList(t, got[i], want[i], "command "+string(rune('0'+i)))
	}
}

func TestOtherCLIsPatchOrAgyWriteOutside(t *testing.T) {
	WIN := winPolicy()
	wantDeny(t, Check("apply_patch", m("input", "*** Begin Patch\n*** Add File: ../../evil.md\n+x\n*** End Patch"), WIN, "", ""), "patch outside")
	wantDeny(t, Check("write_to_file", m("TargetFile", `D:\x.md`, "CodeContent", "x"), WIN, "", ""), "agy outside")
	wantAllow(t, Check("apply_patch", m("input", "*** Begin Patch\n*** Add File: research/r.md\n+x\n*** End Patch"), WIN, "", ""), "patch inside")
}

func TestWSLFloorOwnFoldersByLinuxPaths(t *testing.T) {
	unc := `\\wsl.localhost\Ubuntu\home\me\office`
	policy := Policy{
		Cwd:   unc,
		Roots: []string{unc, `\\wsl.localhost\Ubuntu\home\me\office\hive`, `\\wsl.localhost\Ubuntu\home\me\office\hive\agents\god`, "/tmp"},
		Git:   true, Contained: true, Home: `\\wsl.localhost\Ubuntu\home\me`,
	}
	hive := "/home/me/office/hive"
	cases := []struct {
		tool  string
		input map[string]any
	}{
		{"Write", m("file_path", hive+"/agents/god/outbox/to-worker.json", "content", "{}")},
		{"Bash", cmdIn("cat > " + hive + "/agents/god/outbox/to-worker.json <<'X'\n{}\nX")},
		{"Bash", cmdIn("cd " + hive + ` && python3 -c "print(1)"`)},
		{"Bash", cmdIn("cd /home/me/office && ls hive/agents/god/outbox")},
		{"Write", m("file_path", `\\wsl.localhost\Ubuntu\home\me\office\hive\tasks.json`, "content", "{}")},
		{"Write", m("file_path", `\\wsl$\Ubuntu\home\me\office\research\r.md`, "content", "x")},
		{"Bash", cmdIn("echo hi > ~/office/hive/board.md")},
	}
	for _, c := range cases {
		wantAllow(t, Check(c.tool, c.input, policy, "/c/Users/me", ""), c.tool+" "+jsString(c.input["command"])+jsString(c.input["file_path"]))
	}
	wantDeny(t, Check("Write", m("file_path", "/home/me/other/x.txt", "content", "x"), policy, "/c/Users/me", ""), "elsewhere in distro")
	wantDeny(t, Check("Bash", cmdIn("rm -rf /etc/x"), policy, "/c/Users/me", ""), "rm /etc/x")
	wantDeny(t, Check("Write", m("file_path", "C:/Windows/x.txt", "content", "x"), policy, "/c/Users/me", ""), "windows side")
}

func TestWSLFloorRelativeToHookCwd(t *testing.T) {
	office := `\\wsl.localhost\Ubuntu\home\zeroge\offices\wsl-guardcwd`
	policy := Policy{
		Cwd:   office,
		Roots: []string{office, office + `\hive\agents\god`, office + `\hive`, "/tmp", `\\wsl.localhost\Ubuntu\home\zeroge\.claude\projects`},
		Git:   false, Contained: true, Home: `\\wsl.localhost\Ubuntu\home\zeroge`,
	}
	lin := "/home/zeroge/offices/wsl-guardcwd"
	call := func(command, cwd string) *Verdict {
		return Check("Bash", cmdIn(command), policy, `C:\Users\me`, cwd)
	}
	for _, c := range [][2]string{
		{lin + "/hive/agents/god/inbox", "cd ../.. && pwd"},
		{lin + "/hive/agents/god/inbox", "ls ../.. && echo done > ../../../board.md"},
		{lin + "/hive/research", "echo x >> ../agents/god/memory.md"},
		{lin + "/hive/research", "cd " + lin + "/hive/agents/god/inbox && echo y >> ../memory.md && cd ../../.. && pwd"},
		{lin, "cd hive/research && echo x >> ../board.md"},
		{lin, "pushd hive/agents/god/inbox && echo x > ../memory.md && popd && echo y > hive/board.md"},
		{"/home/zeroge/.claude/projects/-home-zeroge-offices", "echo x > notes.md"},
	} {
		wantAllow(t, call(c[1], c[0]), c[0]+": "+c[1])
	}
	for _, c := range [][2]string{
		{lin + "/hive/research", "echo z > /home/zeroge/escape.txt"},
		{lin + "/hive/research", "echo z > ../../../escape.txt"},
		{lin + "/hive/agents/god/inbox", "cd ../../../../.. && rm -rf offices"},
		{lin, "cd hive && cd ../.. && touch x"},
		// A cd inside a subshell does not move the commands after it.
		{lin, "(cd hive/agents/god/inbox) && echo z > ../../../../escape.txt"},
		{lin, "pushd hive/agents/god/inbox && popd && echo z > ../escape.txt"},
		{lin + "/hive", "git status"},
	} {
		wantDeny(t, call(c[1], c[0]), c[0]+": "+c[1])
	}
	// No cwd from the hook (other CLIs): the folder it was started in.
	wantDeny(t, call("echo x >> ../agents/god/memory.md", ""), "no cwd: from the start folder")
	wantAllow(t, call("cd hive/research && echo x >> ../agents/god/memory.md", ""), "no cwd: cd then write")
}

func TestShellCwdCountsOnWindowsAndCdMovesWhatFollows(t *testing.T) {
	WIN := winPolicy()
	wider := with(WIN, func(p *Policy) { p.Roots = append(p.Roots, `G:\office`) })
	wantAllow(t, Check("Bash", cmdIn("echo x > ../hive/board.md"), wider, `C:\Users\me`, `G:\office\research`), "hook cwd on Windows")
	wantAllow(t, bashWin(`cd G:\office\hive\agents\jim && echo x > ..\..\board.md`, WIN), "cd then ..\\..")
	wantAllow(t, bashWin(`cd /d G:\office\hive && echo x > tasks.json`, WIN), "cd /d")
	wantDeny(t, bashWin(`cd G:\office\hive && echo x > ..\escape.txt`, WIN), "cd then escape")
	wantDeny(t, Check("Write", m("file_path", "../x.txt"), WIN, `C:\Users\me`, `C:\work\shop`), "write ../ from shop")
	wantAllow(t, Check("Write", m("file_path", "../shop/x.txt"), WIN, `C:\Users\me`, `C:\work\shop\src`), "write ../shop from src")
}
