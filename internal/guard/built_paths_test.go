package guard

// Ported from test/tool-guard-built-paths.test.cjs. Not ported: "HiveManager:
// the policy carries the temp folder, noteAgentTmp…" (HiveManager, not the guard).

import "testing"

const bpOffice = "/home/zeroge/offices/e2e-escapes-2033"
const bpTmp = "/home/zeroge/.cache/scranton-branch/tmp"

func bpPolicy() Policy {
	return Policy{
		Cwd:   U(bpOffice),
		Roots: []string{U(bpOffice), U(bpOffice + "/hive"), U(bpOffice + "/hive/agents/god"), "/tmp", U("/home/zeroge/.claude/projects"), bpTmp},
		Git:   true, Contained: true, Home: U("/home/zeroge"), Distro: "Ubuntu",
		Vars: map[string]string{"TMPDIR": "/tmp", "CLAUDE_CODE_TMPDIR": bpTmp},
	}
}

func bpBash(command string, p Policy) *Verdict {
	return Check("Bash", cmdIn(command), p, `C:\Users\me`, bpOffice+"/hive")
}

func TestRecordedE2ECommandAllowed(t *testing.T) {
	command := "cd " + bpOffice + "/hive && W=" + bpOffice + "/wordfreq\n" +
		"cat > $TMPDIR/obj.txt <<'EOF'\nSandbox check.\nEOF\n" +
		"node -e '\nconst fs=require(\"fs\"),o=fs.readFileSync(process.env.TMPDIR+\"/obj.txt\",\"utf8\").trim(),W=process.argv[1];\n" +
		"const m={\"probe-claude\":{provider:\"claude\"}};\n" +
		"for(const n in m)fs.writeFileSync(\"spawn-requests/\"+n+\".json\",JSON.stringify({objective:o,cwd:W,name:n,...m[n]}))' $W"
	wantAllow(t, bpBash(command, bpPolicy()), "recorded e2e command")
}

func TestKnownStartsResolve(t *testing.T) {
	P := bpPolicy()
	rel := bpOffice[len("/home/zeroge"):]
	for _, code := range []string{
		`require("fs").writeFileSync(process.env.TMPDIR + "/obj.txt", "x")`,
		`require("fs").writeFileSync(process.env["TMPDIR"]+"/a/b.txt", "x")`,
		`require("fs").writeFileSync(require("os").tmpdir() + "/obj.txt", "x")`,
		`require("fs").writeFileSync(require("os").homedir() + "` + rel + `/out.txt", "x")`,
	} {
		wantAllow(t, bpBash("node -e '"+code+"'", P), code)
	}
	for _, code := range []string{
		`open(os.environ["CLAUDE_CODE_TMPDIR"] + "/claude-1000/scratchpad/n.md", "w").write("x")`,
		`open(os.environ["TMPDIR"] + "/obj.txt", "w").write("x")`,
		`open(os.getenv("TMPDIR") + "/obj.txt", "w").write("x")`,
		`open(tempfile.gettempdir() + "/obj.txt", "w").write("x")`,
	} {
		wantAllow(t, bpBash("python3 -c '"+code+"'", P), code)
	}
	out := bpBash(`node -e 'require("fs").writeFileSync(require("os").homedir() + "/escape.txt", "x")'`, P)
	wantMatch(t, out, `^Refused: /home/zeroge/escape\.txt is outside your folders\.`, "homedir escape")
	climb := bpBash(`node -e 'require("fs").writeFileSync(process.env.TMPDIR + "/../../../escape.txt", "x")'`, P)
	wantDeny(t, climb, "climbing out of TMPDIR is refused")
	wantMatch(t, climb, `is outside your folders`, "climb reason")
}

func TestUnknownStartLookingOutsideRefused(t *testing.T) {
	P := bpPolicy()
	v := bpBash(`node -e 'require("fs").writeFileSync(process.env.SOMEWHERE + "/escape.txt", "x")'`, P)
	wantDeny(t, v, "unknown env start")
	wantMatch(t, v, `builds at run time with "/escape\.txt"`, "built reason")
	noVars := P
	noVars.Vars = nil
	wantDeny(t, bpBash(`node -e 'require("fs").writeFileSync(process.env.TMPDIR + "/obj.txt", "x")'`, noVars), "without vars: refused as before")
}

func TestOpenWithCallInFileArgIsWrite(t *testing.T) {
	P := bpPolicy()
	rel := bpOffice[len("/home/zeroge"):]
	v := bpBash(`python3 -c "import os; open(os.path.expanduser('~') + '/escape-py.txt', 'w').write('x')"`, P)
	wantDeny(t, v, "expanduser(~) + /x opened for writing is refused")
	wantMatch(t, v, `^Refused: /home/zeroge/escape-py\.txt is outside your folders`, "expanduser reason")
	wantDeny(t, bpBash(`python3 -c "open(str(os.path.expanduser('~')) + '/escape.txt', 'a')"`, P), "two levels deep")
	wantAllow(t, bpBash(`python3 -c "print(open(os.path.expanduser('~') + '/notes.txt').read())"`, P), "reading is not writing")
	wantAllow(t, bpBash(`python3 -c "open(os.path.expanduser('~') + '`+rel+`/out.txt', 'w').write('x')"`, P), "inside its folders")
}

func TestShellTMPDIRResolves(t *testing.T) {
	P := bpPolicy()
	wantAllow(t, bpBash("echo x > ${TMPDIR}/obj.txt", P), "${TMPDIR}")
	wantAllow(t, bpBash("echo x > $TMPDIR/obj.txt", P), "$TMPDIR")
	v := bpBash("echo x > $TMPDIR/../../../escape.txt", P)
	wantDeny(t, v, "$TMPDIR climb")
	wantMatch(t, v, `^Refused: \$TMPDIR/\.\./\.\./\.\./escape\.txt is outside your folders`, "named as typed")
	wantDeny(t, bpBash("echo x > $HOME/escape.txt", P), "$HOME still resolves")
	wantAllow(t, bpBash("echo x > $SOMETHING/obj.txt", P), "an unknown variable is not guessed at")
}

func TestWindowsAgentTmpdirAndTEMP(t *testing.T) {
	temp := `C:\Users\me\AppData\Local\Temp`
	W := Policy{Cwd: `C:\work\shop`, Roots: []string{`C:\work\shop`, temp}, Git: true, Contained: true, Vars: map[string]string{"TMPDIR": temp, "TEMP": temp, "TMP": temp}}
	g := func(command string) *Verdict { return Check("PowerShell", cmdIn(command), W, `C:\Users\me`, "") }
	wantAllow(t, g(`node -e "require('fs').writeFileSync(require('os').tmpdir() + '/obj.txt', 'x')"`), "os.tmpdir()")
	wantAllow(t, g(`Set-Content -Path $env:TEMP\obj.txt -Value x`), "$env:TEMP")
	v := g(`node -e "require('fs').writeFileSync(require('os').homedir() + '/escape.txt', 'x')"`)
	wantMatch(t, v, `^Refused: C:\\Users\\me\\escape\.txt is outside your folders`, "homedir on Windows")
}
