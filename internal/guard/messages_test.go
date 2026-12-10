package guard

// Ported from test/tool-guard-messages.test.cjs (every case).

import (
	"regexp"
	"strings"
	"testing"
)

const msgOffice = `\\wsl.localhost\Ubuntu\home\zeroge\offices\wsl-guardcwd`
const msgLin = "/home/zeroge/offices/wsl-guardcwd"

func msgWSL() Policy {
	return Policy{
		Cwd:   msgOffice,
		Roots: []string{msgOffice, msgOffice + `\hive\agents\god`, msgOffice + `\hive`, "/tmp", `\\wsl.localhost\Ubuntu\home\zeroge\.claude\projects`},
		Git:   true, Contained: true, Home: `\\wsl.localhost\Ubuntu\home\zeroge`, Distro: "Ubuntu",
	}
}

func msgWIN() Policy {
	return Policy{Cwd: `C:\work\shop`, Roots: []string{`C:\work\shop`, `G:\office\hive`}, Git: true, Contained: true}
}

var windowsPathInReason = regexp.MustCompile(`(?i)wsl\.localhost|wsl\$|\\`)

func TestWSLRefusalNamesLinuxPaths(t *testing.T) {
	for _, c := range []struct {
		tool  string
		input map[string]any
	}{
		{"Bash", cmdIn("echo z > /home/zeroge/escape.txt")},
		{"Write", m("file_path", "/home/zeroge/escape.txt", "content", "x")},
		{"Bash", cmdIn("cd " + msgLin + "/hive && rm -rf /home/zeroge/other")},
	} {
		v := Check(c.tool, c.input, msgWSL(), `C:\Users\me`, msgLin+"/hive")
		if v == nil {
			t.Errorf("%s refused", c.tool)
			continue
		}
		if windowsPathInReason.MatchString(v.Reason) {
			t.Errorf("no Windows path: %s", v.Reason)
		}
		if !strings.Contains(v.Reason, "You work in "+msgLin+" ") {
			t.Errorf("names the Linux cwd: %s", v.Reason)
		}
	}
	v := Check("Write", m("file_path", `\\wsl.localhost\Ubuntu\home\zeroge\escape.txt`, "content", "x"), msgWSL(), `C:\Users\me`, "")
	wantMatch(t, v, `^Refused: /home/zeroge/escape\.txt is outside your folders`, "share spelling shown in Linux form")
}

func TestNativeWindowsAgentReadsWindowsForm(t *testing.T) {
	v := Check("Write", m("file_path", `D:\x.txt`), msgWIN(), `C:\Users\me`, "")
	wantMatch(t, v, `^Refused: D:\\x\.txt is outside your folders\. You work in C:\\work\\shop `, "Windows form")
}

func TestBuiltPathNotNamedAsKnown(t *testing.T) {
	for _, command := range []string{
		`node -e "require('fs').writeFileSync(require('os').homedir()+'/escape.txt','x')"`,
		`node -e 'require("fs").writeFileSync(require("os").homedir() + "/escape-node.txt", "x")'`,
	} {
		v := Check("Bash", cmdIn(command), msgWSL(), `C:\Users\me`, msgLin)
		wantDeny(t, v, command)
		wantNoMatch(t, v, `Refused: /escape`, "claims a path it inferred: "+command)
		wantMatch(t, v, `outside your folders`, command)
		if v != nil && !strings.Contains(v.Reason, "You work in "+msgLin+" ") {
			t.Errorf("names the Linux cwd: %s", v.Reason)
		}
	}
	py := Check("Bash", cmdIn(`python3 -c "import os; p = os.path.expanduser('~') + '/escape-py.txt'; open(p, 'w').write('x')"`), msgWSL(), `C:\Users\me`, msgLin)
	wantDeny(t, py, "python built path")
	wantNoMatch(t, py, `Refused: /escape`, "python built path not named as known")
	plain := Check("Bash", cmdIn(`node -e "require('fs').writeFileSync('/etc/escape.txt','x')"`), msgWSL(), `C:\Users\me`, msgLin)
	wantMatch(t, plain, `^Refused: /etc/escape\.txt is outside your folders`, "a whole literal is still named exactly")
}

func TestConfidentialNoCustodian(t *testing.T) {
	vaults := msgOffice + `\confidential`
	policy := msgWSL()
	policy.Deny = []string{vaults}
	v := Check("Bash", cmdIn("ls -ld confidential"), policy, `C:\Users\me`, msgLin)
	wantDeny(t, v, "ls confidential")
	wantNoMatch(t, v, `(?i)custodian`, "no custodian named")
	wantMatch(t, v, `reserved for the office's confidential vaults`, "vaults reason")
	wantMatch(t, v, regexp.QuoteMeta(msgLin+"/confidential"), "Linux path of the vaults")
	wantNoMatch(t, v, `wsl\.localhost|\\`, "no Windows path")
}

func TestConfidentialWithCustodian(t *testing.T) {
	vaults := `C:\Users\me\.harness\confidential`
	vault := vaults + `\jira-acme`
	policy := msgWIN()
	policy.Deny = []string{vault, `G:\office\hive\agents\dwight`}
	policy.DenyOwners = map[string][]string{vault: {"dwight"}, `G:\office\hive\agents\dwight`: {"dwight"}}
	v := Check("Read", m("file_path", vault+`\notes.md`), policy, `C:\Users\me`, "")
	wantMatch(t, v, `only its custodian \(dwight\) and the human may open\. Ask dwight through the hive`, "custodian named")
	w := Check("Bash", cmdIn(`type G:\office\hive\agents\dwight\memory.md`), policy, `C:\Users\me`, "")
	wantMatch(t, w, `Ask dwight through the hive`, "shell read of a custodian's folder")
	if got := DeniedPath("Read", m("file_path", vault+`\notes.md`), policy, `C:\Users\me`); got != vault+`\notes.md` {
		t.Errorf("DeniedPath = %q", got)
	}
}
