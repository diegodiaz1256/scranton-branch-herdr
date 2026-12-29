package guard

import "testing"

const rtProj = "/home/u/shop"

func rtPolicy() Policy {
	return Policy{Cwd: rtProj, Roots: []string{rtProj, "/tmp"}, Git: true, Contained: true, Home: "/home/u"}
}

// Field report: API routes, URL templates and comments in code were refused
// as paths "outside your folders".
func TestRoutesAndCommentsAreNotPaths(t *testing.T) {
	for _, c := range []string{
		`node -e "require('fs').writeFileSync('r.js', 'app.get(\'/api/v1/users\')')"`,
		"node -e 'const r=\"/api/v1/orders\"; require(\"fs\").writeFileSync(\"r.json\", JSON.stringify({r}))'",
		"node -e 'const u=`/notifications/${id}`; require(\"fs\").writeFileSync(\"r.txt\", u)'",
		"python3 - <<'EOF'\nfrom pathlib import Path\np = Path('src/api.ts')\ns = p.read_text()\ns = s.replace('\"/me\"', '\"/api/v2/me\"')\ns = s.replace(\"/me\", \"/users/me\")\np.write_text(s)\nEOF",
		"python3 - <<'EOF'\nopen('src/a.ts','w').write('''/** Loads it.\n * @param id\n */\nexport const get = (id: string) => http.get(`/notifications/${id}`)\nrouter.post(\"/home\", h)\n''')\nEOF",
		"node - <<'EOF'\nconst fs = require('fs');\nfs.writeFileSync('a.ts', \"/** JSDoc */\" + body + \"/**\");\nfs.appendFileSync('a.ts', '/home/:id/settings');\nEOF",
		"python3 - <<'EOF'\ns = open('a.ts').read()\ns = s.replace(\"import a from '../../lib/a'\", \"import a from '../../lib/b'\")\nopen('a.ts', 'w').write(s)\nEOF",
		"node -e 'const x=require(\"../../tools/x\"); require(\"fs\").writeFileSync(\"o.json\", x.y)'",
		"sed -i 's#/api/v1#/api/v2#g' src/api.ts",
		"sed -i '/\\/\\*\\*/d' src/api.ts",
		"sed -i -e '/me/d' -e 's|/home|/start|' src/api.ts",
		"perl -pi -e 's{/api/v1}{/api/v2}' src/api.ts",
		"perl -0pi -e 's#\"/me\"#\"/users/me\"#' src/api.ts",
		"cat > src/r.ts <<'EOF'\n/** Routes. */\nexport const R = { me: \"/me\", n: `/notifications/${id}` }\nEOF",
		"echo '/api/v1/users' >> routes.txt",
		"printf '/** x */\\n' > a.js",
		"grep -rn '/api/v1' src > out.txt",
		"tee src/r.ts <<'EOF'\n\"/me\"\nEOF",
		"curl -s -X POST localhost:3000/api/v1/x -o out.json",
		"awk '/me/ {print}' a > b",
	} {
		wantAllow(t, Check("Bash", cmdIn(c), rtPolicy(), "", rtProj), c)
	}
}

// What is a file stays checked, however the code names it.
func TestRealWritesNextToRoutesStillRefused(t *testing.T) {
	homeExists(t)
	for _, c := range []string{
		`node -e "const p='/etc/cron.d/x'; require('fs').writeFileSync(p, '/api/v1')"`,
		`node -e "require('fs').writeFileSync('/home/u/.bashrc', '/** x */')"`,
		`node -e "require('fs').copyFileSync('a', '/home/u/other/a')"`,
		`node -e "require('fs').rmSync('/home', {recursive: true})"`,
		`node -e "require('fs').renameSync('a', '../../a')"`,
		`python3 -c "import os; os.replace('a', '/home/u/a')"`,
		`python3 -c "import os; os.replace('/home/u/a', 'a')"`,
		`python3 -c "from pathlib import Path; Path('a').replace('/home/u/a')"`,
		`python3 -c "import shutil; [shutil.rmtree(p) for p in ['/home/u/a', '/api']]"`,
		"python3 - <<'EOF'\nfor p in ['/etc/hosts']:\n    open(p, 'w').write('/api')\nEOF",
		"python3 - <<'EOF'\nexec('''open(\"/etc/hosts\", \"w\")''')\nEOF",
		`python3 -c "open('x','w').write(open('/etc/hosts','a').name)"`,
		`echo /api > /etc/hosts`,
		`rm -rf /api/v1`,
	} {
		wantDeny(t, Check("Bash", cmdIn(c), rtPolicy(), "", rtProj), c)
	}
}

// homeExists: /home is a folder of the machine, as on Linux (a Mac may not
// have it, and then a path below it in code is taken for a route).
func homeExists(t *testing.T) {
	old := topExists
	topExists = func(name string) bool { return name == "home" || old(name) }
	t.Cleanup(func() { topExists = old })
}
