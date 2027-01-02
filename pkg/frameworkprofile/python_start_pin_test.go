package frameworkprofile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

// The coding-agent eval's source fixtures. deploy-flask-render (2026-11-17)
// deployed render-examples/flask-hello-world: app.py holds
// `app = Flask(__name__)`, requirements.txt declares Flask and Gunicorn, and
// there is no Procfile and no main.py. `gregale deploy --dry-run` showed
// `gunicorn app:app`, but the guest ran Railpack's
// `gunicorn --bind 0.0.0.0:${PORT:-8000} main:app` and crash-looped on
// ModuleNotFoundError until liveness_exhausted. render-examples/fastapi has
// main.py with `app = FastAPI()` and requirements.txt `fastapi[all]`, which
// names no uvicorn, so Railpack ran `python main.py`: it defines the app and
// exits 0, while the dry-run showed `uvicorn main:app` (#7531). The located
// start is now pinned over the image's (ADR-1500 amendment 4), through the
// CLI's directory read and apid's archive read alike.
var evalSourceFixtures = []struct {
	dir, framework, command string
}{
	{"testdata/flask-hello-world", "flask", "gunicorn app:app --bind 0.0.0.0:$PORT"},
	{"testdata/fastapi-hello-world", "fastapi", "uvicorn main:app --host 0.0.0.0 --port $PORT"},
}

func TestAnalyzePinsEvalSourceStarts(t *testing.T) {
	t.Parallel()
	for _, fixture := range evalSourceFixtures {
		entries := map[string]string{}
		files, err := os.ReadDir(fixture.dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range files {
			body, err := os.ReadFile(filepath.Join(fixture.dir, file.Name()))
			if err != nil {
				t.Fatal(err)
			}
			entries["repo/"+file.Name()] = string(body)
		}
		analyze := map[string]func(*testing.T) (Profile, error){
			"directory": func(*testing.T) (Profile, error) { return AnalyzeDir(fixture.dir) },
			"archive": func(t *testing.T) (Profile, error) {
				return AnalyzeTarballAtRoot(writeProfileArchive(t, entries), "")
			},
		}
		for read, run := range analyze {
			t.Run(filepath.Base(fixture.dir)+"/"+read, func(t *testing.T) {
				t.Parallel()
				got, err := run(t)
				if err != nil {
					t.Fatal(err)
				}
				if got.Framework != fixture.framework || got.StartCommand != fixture.command || !got.StartPinned || !got.Inferred || got.StartFromConfig {
					t.Fatalf("profile = %+v, want %s, pinned %q", got, fixture.framework, fixture.command)
				}
			})
		}
	}
}

func TestAnalyzePythonStartPinned(t *testing.T) {
	t.Parallel()
	const flaskApp = "from flask import Flask\napp = Flask(__name__)\n"
	tests := []struct {
		name    string
		files   fstest.MapFS
		command string
		pinned  bool
	}{
		{
			name: "fastapi in app.py with uvicorn",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("fastapi\nuvicorn[standard]\n")},
				"app.py":           {Data: []byte("from fastapi import FastAPI\napp = FastAPI()\n")},
			},
			command: "uvicorn app:app --host 0.0.0.0 --port $PORT", pinned: true,
		},
		{
			name: "flask object under another name in server.py",
			files: fstest.MapFS{
				"pyproject.toml": {Data: []byte("[project]\ndependencies = [\"flask>=3\", \"gunicorn>=23\"]\n")},
				"server.py":      {Data: []byte("from flask import Flask\napplication = Flask(__name__)\n")},
			},
			command: "gunicorn server:application --bind 0.0.0.0:$PORT", pinned: true,
		},
		{
			name: "main.py defines the app Railpack names",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("flask\ngunicorn\n")},
				"main.py":          {Data: []byte(flaskApp)},
			},
			command: "gunicorn main:app --bind 0.0.0.0:$PORT",
		},
		{
			name: "main.py may re-export the app",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("flask\ngunicorn\n")},
				"app.py":           {Data: []byte(flaskApp)},
				"main.py":          {Data: []byte("from app import app\n")},
			},
			command: "gunicorn app:app --bind 0.0.0.0:$PORT",
		},
		{
			name: "main package",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("flask\ngunicorn\n")},
				"app.py":           {Data: []byte(flaskApp)},
				"main/__init__.py": {Data: []byte("from app import app\n")},
			},
			command: "gunicorn app:app --bind 0.0.0.0:$PORT",
		},
		{
			// Railpack runs `python app.py`, and the plan says so: the server
			// is not installed (prod hunt r180).
			name: "no gunicorn",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("flask\n# gunicorn in production\n")},
				"app.py":           {Data: []byte(flaskApp)},
			},
			command: "python app.py",
		},
		{
			name: "entrypoint guessed",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("flask\ngunicorn\n")},
				"app.py":           {Data: []byte("from factory import create_app\n")},
			},
			command: "gunicorn app:app --bind 0.0.0.0:$PORT",
		},
		{
			name: "Procfile web process",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("flask\ngunicorn\n")},
				"app.py":           {Data: []byte(flaskApp)},
				"Procfile":         {Data: []byte("web: gunicorn --workers 2 app:app\n")},
			},
			command: "gunicorn --workers 2 app:app",
		},
		{
			name: "railpack.json start command",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("flask\ngunicorn\n")},
				"app.py":           {Data: []byte(flaskApp)},
				"Procfile":         {Data: []byte("web: gunicorn app:app\n")},
				"railpack.json":    {Data: []byte(`{"deploy":{"startCommand":"gunicorn -w 4 app:app"}}`)},
			},
			command: "gunicorn -w 4 app:app",
		},
		{
			name: "fastapi[standard] in app.py",
			files: fstest.MapFS{
				"pyproject.toml": {Data: []byte("[project]\ndependencies = [\"fastapi[standard]>=0.115\"]\n")},
				"app.py":         {Data: []byte("from fastapi import FastAPI\napp = FastAPI()\n")},
			},
			command: "uvicorn app:app --host 0.0.0.0 --port $PORT", pinned: true,
		},
		{
			name: "no Railpack main file",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("fastapi\nuvicorn\n")},
				"src/__init__.py":  {Data: []byte("")},
				"src/api.py":       {Data: []byte("from fastapi import FastAPI\napp = FastAPI()\n")},
			},
			command: "uvicorn src.api:app --host 0.0.0.0 --port $PORT", pinned: true,
		},
		{
			// Railpack runs `python main.py`, which serves.
			name: "main.py starts uvicorn itself",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("fastapi[standard]\n")},
				"main.py": {Data: []byte("import uvicorn\nfrom fastapi import FastAPI\napp = FastAPI()\n\n" +
					"if __name__ == \"__main__\":\n    uvicorn.run(app, host=\"0.0.0.0\", port=8000)\n")},
			},
			command: "uvicorn main:app --host 0.0.0.0 --port $PORT",
		},
		{
			name: "fastapi without a server",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("fastapi\n")},
				"main.py":          {Data: []byte("from fastapi import FastAPI\napp = FastAPI()\n")},
			},
			command: "python main.py",
		},
		{
			name: "django",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("django\ngunicorn\n")},
				"manage.py":        {Data: []byte("")},
				"site/wsgi.py":     {Data: []byte("from django.core.wsgi import get_wsgi_application\napplication = get_wsgi_application()\n")},
				"site/settings.py": {Data: []byte("WSGI_APPLICATION = 'site.wsgi.application'\n")},
				"site/__init__.py": {Data: []byte("")},
			},
			command: "gunicorn site.wsgi:application --bind 0.0.0.0:$PORT",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := Analyze(tt.files)
			if err != nil {
				t.Fatal(err)
			}
			if got.StartCommand != tt.command || got.StartPinned != tt.pinned {
				t.Fatalf("start = %q pinned %t, want %q pinned %t", got.StartCommand, got.StartPinned, tt.command, tt.pinned)
			}
		})
	}
}

// gregale.yaml's hosting.start already replaces the image's command; it is
// the customer's and is not reported as pinned.
func TestAnalyzeHostingStartIsNotPinned(t *testing.T) {
	t.Parallel()
	got, err := Analyze(fstest.MapFS{
		"requirements.txt": {Data: []byte("flask\ngunicorn\n")},
		"app.py":           {Data: []byte("from flask import Flask\napp = Flask(__name__)\n")},
		"gregale.yaml":     {Data: []byte("hosting:\n  start: gunicorn -w 2 app:app\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.StartCommand != "gunicorn -w 2 app:app" || !got.StartFromConfig || got.StartPinned {
		t.Fatalf("profile = %+v, want hosting.start from config, not pinned", got)
	}
}

// Prod hunt r180: a Flask or FastAPI app without its server deployed, ran its
// main file, exited at once and failed without naming the missing package.
func TestAnalyzeWarnsWhenThePythonServerIsMissing(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		files   fstest.MapFS
		command string
		server  string
	}{
		"flask": {fstest.MapFS{"requirements.txt": {Data: []byte("flask\n")},
			"app.py": {Data: []byte("from flask import Flask\napp = Flask(__name__)\n")}}, "python app.py", "gunicorn"},
		"flask that serves itself": {fstest.MapFS{"requirements.txt": {Data: []byte("flask\n")},
			"app.py": {Data: []byte("from flask import Flask\napp = Flask(__name__)\nif __name__ == '__main__':\n    app.run(host='0.0.0.0')\n")}}, "python app.py", ""},
		"flask that runs waitress": {fstest.MapFS{"requirements.txt": {Data: []byte("flask\nwaitress\n")},
			"app.py": {Data: []byte("import os\nfrom flask import Flask\nfrom waitress import serve\napp = Flask(__name__)\nserve(app, port=os.environ['PORT'])\n")}}, "python app.py", ""},
		"flask started by a Procfile": {fstest.MapFS{"requirements.txt": {Data: []byte("flask\nwaitress\n")},
			"app.py":   {Data: []byte("from flask import Flask\napp = Flask(__name__)\n")},
			"Procfile": {Data: []byte("web: waitress-serve --port=$PORT app:app\n")}}, "waitress-serve --port=$PORT app:app", ""},
		"flask started by gregale.yaml": {fstest.MapFS{"requirements.txt": {Data: []byte("flask\nwaitress\n")},
			"app.py":       {Data: []byte("from flask import Flask\napp = Flask(__name__)\n")},
			"gregale.yaml": {Data: []byte("hosting:\n  start: waitress-serve --port=$PORT app:app\n")}}, "waitress-serve --port=$PORT app:app", ""},
		"fastapi": {fstest.MapFS{"requirements.txt": {Data: []byte("fastapi\n")},
			"main.py": {Data: []byte("from fastapi import FastAPI\napp = FastAPI()\n")}}, "python main.py", "uvicorn"},
		"fastapi with its server extra": {fstest.MapFS{"requirements.txt": {Data: []byte("fastapi[standard]\n")},
			"main.py": {Data: []byte("from fastapi import FastAPI\napp = FastAPI()\n")}}, "uvicorn main:app --host 0.0.0.0 --port $PORT", ""},
	} {
		got, err := Analyze(tt.files)
		if err != nil {
			t.Fatal(err)
		}
		warned := ""
		for _, warning := range got.Warnings {
			if warning.Code == "python_server_missing" {
				warned = warning.Message
			}
		}
		if got.StartCommand != tt.command || (warned != "") != (tt.server != "") || !strings.Contains(warned, tt.server) {
			t.Errorf("%s: start %q, warning %q; want %q and server %q", name, got.StartCommand, warned, tt.command, tt.server)
		}
	}
}
