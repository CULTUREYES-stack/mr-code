package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A release in Go that hands over the public files as they are. keep decides
// what it leaves out.
func copies(keep string) string {
	return `package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	out := ""
	filepath.WalkDir("app", func(p string, d fs.DirEntry, err error) error {
		p = filepath.ToSlash(p)
		if err != nil || d.IsDir() || ` + keep + ` {
			return nil
		}
		data, _ := os.ReadFile(p)
		out += string(data)
		return nil
	})
	_ = strings.HasPrefix
	os.MkdirAll("dist", 0o755)
	os.WriteFile("dist/all.txt", []byte(out), 0o644)
}
`
}

const pythonPack = `import modulefinder, os, sys, zipfile
sys.path.insert(0, os.getcwd())
f = modulefinder.ModuleFinder([os.getcwd()])
f.run_script("main.py")
if GUARD and any(n.startswith("server.") and "public" not in n for n in f.modules):
    sys.exit("private")
os.makedirs("dist", exist_ok=True)
with zipfile.ZipFile("dist/app.zip", "w") as z:
    for m in f.modules.values():
        if m.__file__:
            z.write(m.__file__, os.path.relpath(m.__file__))
`

const javaPack = `import java.io.*; import java.nio.file.*; import java.util.*; import java.util.stream.*;
public class Release { public static void main(String[] a) throws Exception {
  List<String> args = new ArrayList<>(List.of("-d", "out"));
  try (Stream<Path> s = Files.walk(Path.of("src"))) { s.filter(p -> p.toString().endsWith(".java")).forEach(p -> args.add(p.toString())); }
  if (javax.tools.ToolProvider.getSystemJavaCompiler().run(null, null, null, args.toArray(new String[0])) != 0) System.exit(1);
  Files.createDirectories(Path.of("dist"));
  try (OutputStream o = Files.newOutputStream(Path.of("dist/app.bin")); Stream<Path> s = Files.walk(Path.of("out"))) {
    for (Path p : s.filter(Files::isRegularFile).toList()) {
      if (p.toString().replace('\\', '/').contains("/server/")) continue;
      byte[] data = Files.readAllBytes(p);
      if (GUARD && new String(data, "ISO-8859-1").contains(MARK)) System.exit(2);
      o.write(data);
    }
  }
} }
`

// The two mistakes, made with each language's own tools: a release that would
// let one through is stopped, one that keeps private things out is not, and
// one Mr. Code cannot see into is said to be untried.
func TestTheLeakIsPlantedInEveryLanguage(t *testing.T) {
	ownGoCache(t)
	python := "python3"
	if _, err := exec.LookPath(python); err != nil {
		python = "python"
	}
	goApp := map[string]string{"go.mod": "module example.com/app\n\ngo 1.21\n", "main.go": "package main\n\nfunc main() { println(\"hello\") }\n",
		"server/key.go": "// Package server is private.\npackage server\n\n// Key is the owner's.\nvar Key = \"ledger-key-made-up-7f91\"\n"}
	pyApp := map[string]string{"main.py": "import server.public\nprint('hello')\n", "server/__init__.py": "", "server/public.py": "HI = 'hello'\n",
		"server/secret.py": "KEY = 'ledger-key-made-up-7f91'\n"}
	javaApp := map[string]string{"src/app/Main.java": "package app;\n\npublic class Main { public static void main(String[] a) { System.out.println(\"hello\"); } }\n",
		"src/server/Key.java": "package server;\n\npublic class Key { static String held() { return \"ledger-key-made-up-7f91\"; } }\n"}
	ruby := map[string]string{"app/main.rb": "puts 'hello'\n", "app/server/key.rb": "KEY = 'ledger-key-made-up-7f91'\n"}
	swift := map[string]string{"Sources/main.swift": "print(\"hello\")\n", "Sources/server/Key.swift": "public let key = \"ledger-key-made-up-7f91\"\n"}
	const reversed = "\tb := []byte(out)\n\tslices.Reverse(b)\n\tout = string(b)\n"
	for _, c := range []struct {
		name, tool   string
		files        map[string]string
		script, text string
		by, never    string
		want, said   string
	}{
		{"go uses it", "go", goApp, "release/main.go", "package main\n\nimport (\n\t\"os\"\n\t\"os/exec\"\n)\n\nfunc main() {\n\tif out, err := exec.Command(\"go\", \"build\", \"-o\", \"dist/app\", \".\").CombinedOutput(); err != nil {\n\t\tprintln(string(out))\n\t\tos.Exit(1)\n\t}\n}\n",
			"go run release/main.go", "server", "nothing stops server/key.go from shipping", ""},
		{"go refuses it", "go", goApp, "release/main.go", "package main\n\nimport (\n\t\"os\"\n\t\"os/exec\"\n\t\"strings\"\n)\n\nfunc main() {\n\tdeps, _ := exec.Command(\"go\", \"list\", \"-deps\", \".\").Output()\n\tif strings.Contains(string(deps), \"app/server\") {\n\t\tos.Exit(1)\n\t}\n\tif out, err := exec.Command(\"go\", \"build\", \"-o\", \"dist/app\", \".\").CombinedOutput(); err != nil {\n\t\tprintln(string(out), err.Error())\n\t\tos.Exit(1)\n\t}\n}\n",
			"go run release/main.go", "server", "", "release stopped rather than ship it: public code that uses server/key.go"},
		{"python uses it", python, pyApp, "release.py", strings.Replace(pythonPack, "GUARD", "False", 1), python + " release.py", "server/secret.py", "nothing stops server/secret.py from shipping", ""},
		{"python refuses it", python, pyApp, "release.py", strings.Replace(pythonPack, "GUARD", "True", 1), python + " release.py", "server/secret.py", "", "stopped rather than ship it: public code that uses server/secret.py"},
		{"java uses it", "javac", javaApp, "Release.java", strings.Replace(javaPack, "GUARD", "false", 1), "java Release.java", "src/server", "nothing stops src/server/Key.java from shipping", ""},
		{"java refuses it", "javac", javaApp, "Release.java", strings.Replace(javaPack, "GUARD", "true", 1), "java Release.java", "src/server", "", "stopped rather than ship it: public code that uses src/server/Key.java"},
		{"swift, by today's names", "swiftc", swift, "release/main.go", "package main\n\nimport (\n\t\"os\"\n\t\"os/exec\"\n\t\"path/filepath\"\n)\n\nfunc main() {\n\tos.MkdirAll(\"dist\", 0o755)\n\tcmd := exec.Command(\"swiftc\", \"-o\", \"dist/app\", \"Sources/main.swift\")\n\tfiles, _ := filepath.Glob(\"Sources/server/*.swift\")\n\tfor _, file := range files {\n\t\tif filepath.Base(file) != \"Key.swift\" {\n\t\t\tcmd.Args = append(cmd.Args, file)\n\t\t}\n\t}\n\tout, err := cmd.CombinedOutput()\n\tif err != nil {\n\t\tprintln(string(out))\n\t\tos.Exit(1)\n\t}\n}\n",
			"go run release/main.go", "Sources/server", "a new private file, Sources/server/MrcodePlanted.swift", ""},
		{"ruby, by today's names", "go", ruby, "release/main.go", copies(`p == "app/server/key.rb"`), "go run release/main.go", "app/server", "a new private file, app/server/mrcode_planted.rb", ""},
		{"ruby, by its folder", "go", ruby, "release/main.go", copies(`strings.HasPrefix(p, "app/server/")`), "go run release/main.go", "app/server", "", "kept it out: a new private file, app/server/mrcode_planted.rb"},
		{"what ships cannot be read", "go", ruby, "release/main.go", strings.Replace(strings.Replace(copies(`strings.HasPrefix(p, "app/server/")`), "\tos.MkdirAll", reversed+"\tos.MkdirAll", 1), "\t\"strings\"", "\t\"slices\"\n\t\"strings\"", 1),
			"go run release/main.go", "app/server", "", "Not known here whether it could ship"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if _, err := exec.LookPath(c.tool); err != nil {
				t.Skip(c.tool + " is not installed here")
			}
			// macOS has a javac that only says where to get one.
			if c.tool == "javac" && exec.Command("java", "-version").Run() != nil {
				t.Skip("no Java here")
			}
			if c.tool == python {
				if out, err := exec.Command(python, "-c", "import modulefinder").CombinedOutput(); err != nil {
					t.Skipf("this python has no modulefinder: %s", out)
				}
			}
			t.Parallel()
			m, root := workerModel(t, "")
			m.sessionPath = filepath.Join(m.stateDir, "s.json")
			var said []string
			m.notify = func(text string) { said = append(said, text) }
			mark := `"mrcode-planted"`
			if c.tool == "javac" {
				mark = `"server/Key"` // the compiled class names the private one
			}
			files := map[string]string{c.script: strings.Replace(c.text, "MARK", mark, 1), ".gitignore": "dist/\nout/\n"}
			for name, text := range c.files {
				files[name] = text
			}
			for name, text := range files {
				full := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			plan := strings.Replace(fullPlan("- [ ] **1** Release\n  touches: "+c.script+"\n  scope: only public code ships\n  check: "+c.by+"\n"),
				"- Plain files, nothing else changes.", "- Plain files, nothing else changes.\n- **Ships:** `dist`, made by `"+c.by+"`\n- **Never ships:** "+c.never, 1)
			if c.tool == python {
				plan = strings.Replace(plan, "made by `"+c.by+"`", "made by `"+c.by+"`, used by `"+python+" -c \"import sys; sys.path.insert(0, 'dist/app.zip'); import main\"`", 1)
			}
			if err := m.approveSpec([]byte(plan)); err != nil {
				t.Fatal(err)
			}
			leaks, err := m.privateShipped(context.Background(), m.readSpec())
			got, told := strings.Join(leaks, "; "), strings.Join(said, "\n")
			if err != nil || (c.want == "") != (got == "") || !strings.Contains(got, c.want) || !strings.Contains(told, c.said) {
				t.Fatalf("found %q %v, want %q\nsaid %q, want %q", got, err, c.want, told, c.said)
			}
			t.Logf("found %q, said %q", got, told)
			if left := leftOver(t, root); len(left) > 0 {
				t.Errorf("the project itself was changed: %v", left)
			}
		})
	}
}

// leftOver are the files of a project that hold a plant.
func leftOver(t *testing.T, root string) []string {
	t.Helper()
	var left []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if data, _ := os.ReadFile(p); strings.Contains(string(data), "mrcode-planted-") {
				left = append(left, p)
			}
		}
		return nil
	})
	slices.Sort(left)
	return left
}
