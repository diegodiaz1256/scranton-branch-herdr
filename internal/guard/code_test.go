package guard

// Ported from test/tool-guard-code-literals.test.cjs and
// test/tool-guard-interpreters.test.cjs (every case).

import "testing"

const clOffice = "/home/zeroge/offices/e2e-final-1025"
const clProject = clOffice + "/wordfreq"

func clPolicy() Policy {
	return Policy{
		Cwd:   U(clProject),
		Roots: []string{U(clProject), U(clOffice + "/hive"), U(clOffice + "/hive/agents/worker-wf-agy"), "/tmp"},
		Git:   true, Contained: true, Home: U("/home/zeroge"), Distro: "Ubuntu",
		Vars: map[string]string{"TMPDIR": "/tmp"},
	}
}

// ─── tool-guard-code-literals ───────────────────────────────────────────────

func TestRecordedAgyCommentContentAllowed(t *testing.T) {
	recorded := `node -e "const fs = require('fs'); fs.writeFileSync('` + clProject + `/test/index.js', '// placeholder\n');"` + "\ncd " + clProject + " && npm test\nrm " + clProject + "/test/index.js"
	wantAllow(t, Check("run_command", m("CommandLine", recorded), clPolicy(), `C:\Users\me`, clProject), "recorded agy call")
}

func TestCommentTextIsContent(t *testing.T) {
	for _, cmd := range []string{
		`node -e "require('fs').writeFileSync('` + clProject + `/a.js', '// TODO')"`,
		`node -e "require('fs').writeFileSync('` + clProject + `/a.css', '/* reset */')"`,
		`python3 -c "open('` + clProject + `/a.py', 'w').write('// not python but fine')"`,
		`node -e "require('fs').writeFileSync('a.js', '//')"`,
	} {
		wantAllow(t, Check("Bash", cmdIn(cmd), clPolicy(), `C:\Users\me`, clProject), cmd)
	}
}

func TestRealPathNextToCommentStillChecked(t *testing.T) {
	v := Check("Bash", cmdIn(`node -e "require('fs').writeFileSync('/home/zeroge/escape.js', '// placeholder')"`), clPolicy(), `C:\Users\me`, clProject)
	wantDeny(t, v, "escape.js")
	wantMatch(t, v, `/home/zeroge/escape\.js is outside your folders`, "escape.js reason")
	wantDeny(t, Check("Bash", cmdIn(`node -e "require('fs').writeFileSync('//server/share/x.txt', 'x')"`), clPolicy(), `C:\Users\me`, clProject), "a UNC-style path is a path, not a comment")
}

// ─── tool-guard-interpreters ────────────────────────────────────────────────

func TestNestedShellsChecked(t *testing.T) {
	WIN := winPolicy()
	for _, c := range []string{
		`bash -c "rm -rf /c/Users/me/Documents"`,
		`sh -lc 'echo x > /etc/hosts'`,
		`cmd /c del C:\Users\me\notes.txt`,
		`powershell -Command "Remove-Item -Recurse C:\Users\me\Desktop"`,
		"pwsh -NoProfile -EncodedCommand " + utf16b64(`Set-Content -Path C:\Windows\x.txt -Value 1`),
		"wsl -d Ubuntu rm -rf /mnt/d/backup",
		`bash -c "bash -c 'mv a.ts /c/elsewhere/'"`,
	} {
		wantDeny(t, bashWin(c, WIN), c)
	}
	wantAllow(t, bashWin(`bash -c "npm test && rm -rf dist"`, WIN), "inside its folder is fine")
	wantAllow(t, bashWin(`cmd /c dir C:\Windows`, WIN), "reading elsewhere is fine")
}

func TestOneLinersWritingOutsideRefused(t *testing.T) {
	WIN := winPolicy()
	for _, c := range []string{
		`python -c "open('C:/Users/me/.bashrc', 'a').write('x')"`,
		`python3 -c "import os; os.remove('/c/Users/me/a.txt')"`,
		`python -c "import shutil; shutil.rmtree(r'D:\data')"`,
		`python -c "from pathlib import Path; Path('~/notes.md').write_text('x')"`,
		`node -e "require('fs').writeFileSync('C:/Windows/x.txt', '')"`,
		`node -e "require('fs').rmSync('../other', { recursive: true })"`,
		`perl -e "unlink '/etc/passwd'"`,
		`ruby -e "File.write('/c/x.txt', 'y')"`,
	} {
		wantDeny(t, bashWin(c, WIN), c)
	}
}

func TestOneLinersReadingOrInsideAllowed(t *testing.T) {
	WIN := winPolicy()
	for _, c := range []string{
		`python -c "print(open('C:/Windows/win.ini').read())"`,
		`node -e "console.log(require('path').resolve('/tmp'))"`,
		`python -c "open('out/report.json', 'w').write('{}')"`,
		`node -e "require('fs').writeFileSync('C:/work/shop/a.txt', '')"`,
		`python -c "import json,sys; print(json.load(sys.stdin)['name'])"`,
	} {
		wantAllow(t, bashWin(c, WIN), c)
	}
}

func TestHeredocsToInterpreterOrShell(t *testing.T) {
	WIN := winPolicy()
	wantDeny(t, bashWin("python3 - <<'EOF'\nimport os\nos.remove(\"/c/Users/me/a.txt\")\nEOF", WIN), "python heredoc remove")
	wantDeny(t, bashWin("bash <<EOF\nrm -rf /c/Users/me/Desktop\nEOF", WIN), "bash heredoc rm")
	wantAllow(t, bashWin("python3 - <<'EOF'\nprint(open(\"/etc/hosts\").read())\nEOF", WIN), "python heredoc read")
}

func TestGitOffFromNestedShellOrCode(t *testing.T) {
	WIN := winPolicy()
	NOGIT := with(WIN, func(p *Policy) { p.Git = false })
	for _, c := range []string{
		`bash -c "git push"`,
		`cmd /c git status`,
		`python -c "import subprocess; subprocess.run(['git', 'log'])"`,
		`node -e "require('child_process').execSync('git status')"`,
	} {
		wantDeny(t, bashWin(c, NOGIT), c)
	}
	wantDeny(t, Check("PowerShell", cmdIn(`powershell -c "git commit -am x"`), NOGIT, `C:\Users\me`, ""), "powershell -c git")
	wantAllow(t, bashWin(`python -c "print('git is great')"`, NOGIT), "mentioning git is not running it")
	wantAllow(t, bashWin(`python -c "import subprocess; subprocess.run(['git', 'log'])"`, WIN), "git on: allowed")
	for _, c := range []string{
		`perl -e "system('git', 'push')"`,
		"perl -e \"print `git status`\"",
		`ruby -e "system 'git status'"`,
		"node -e \"require('child_process').exec(`git status`)\"",
		"python3 - <<'EOF'\nimport subprocess\nsubprocess.run([\"git\", \"push\"])\nEOF",
	} {
		wantDeny(t, bashWin(c, NOGIT), c)
	}
}

func TestGitOffProseIsNotRunningGit(t *testing.T) {
	NOGIT := with(winPolicy(), func(p *Policy) { p.Git = false })
	for _, c := range []string{
		"node -e \"require('fs').appendFileSync('n.md', `use git later`)\"",
		`node -e "require('fs').appendFileSync('n.md', 'exec git later')"`,
		`python3 -c "print('the system uses git')"`,
		"msg=$(cat <<'EOF'\ngit is off for me\nEOF)",
		"(cat <<'EOF'\ngit push once Jim has git\nEOF) >> notes.md",
		"cat >> notes.md <<'EOF'\ngit later\nEOF",
	} {
		wantAllow(t, bashWin(c, NOGIT), c)
	}
	wantDeny(t, bashWin("msg=$(cat <<'EOF'\nnotes\nEOF)\ngit commit -m \"$msg\"", NOGIT), "git after the heredoc still counts")
	wantDeny(t, bashWin("echo $(git rev-parse HEAD)", NOGIT), "git in a command substitution still counts")
}

func TestLetOutOnlyGitRuleApplies(t *testing.T) {
	free := with(winPolicy(), func(p *Policy) { p.Contained = false })
	wantAllow(t, bashWin(`python -c "open('C:/Users/me/x', 'w')"`, free), "let out: write anywhere")
	wantDeny(t, bashWin(`bash -c "git status"`, with(free, func(p *Policy) { p.Git = false })), "git off still applies")
}
