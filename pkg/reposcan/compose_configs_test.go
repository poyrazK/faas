package reposcan

import (
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestComposeConfigFiles(t *testing.T) {
	const top = "configs:\n  nginx_conf:\n    file: ./nginx.conf\n  inline:\n    content: \"hello\\n\"\n" +
		"  from_env:\n    environment: SOME_VAR\n  ext:\n    external: true\n  missing_file:\n    file: ./absent.conf\n  outside:\n    file: ../secret.conf\n"
	files := []string{"nginx.conf", "server { listen 80; }\n"}
	for _, tc := range []struct {
		name, configs string
		want          []api.ConfigFile
		warning       string
	}{
		{"short form defaults to /<source>", "configs: [inline]",
			[]api.ConfigFile{{Target: "/inline", Content: []byte("hello\n")}}, ""},
		{"long form reads the file", "configs:\n      - source: nginx_conf\n        target: /etc/nginx/conf.d/default.conf\n        mode: 0440",
			[]api.ConfigFile{{Target: "/etc/nginx/conf.d/default.conf", Mode: 0o440, Content: []byte("server { listen 80; }\n")}}, ""},
		{"environment configs read the variable at start", "configs: [inline, from_env]",
			[]api.ConfigFile{{Target: "/inline", Content: []byte("hello\n")}, {Target: "/from_env", Environment: "SOME_VAR"}}, ""},
		{"external configs read the variable of their name", "configs:\n      - source: ext\n        target: /etc/app/ext.conf\n        mode: 0440",
			[]api.ConfigFile{{Target: "/etc/app/ext.conf", Mode: 0o440, Environment: "ext"}}, ""},
		{"a file not in the source is left out", "configs: [missing_file, inline]",
			[]api.ConfigFile{{Target: "/inline", Content: []byte("hello\n")}}, `config "missing_file" ignored: file absent.conf is not in the source`},
		{"a file outside the source is left out", "configs: [outside, inline]",
			[]api.ConfigFile{{Target: "/inline", Content: []byte("hello\n")}}, `config "outside" ignored: file "../secret.conf" is outside the source`},
		{"uid and gid are ignored", "configs:\n      - source: inline\n        uid: \"1000\"\n        gid: \"1000\"",
			[]api.ConfigFile{{Target: "/inline", Content: []byte("hello\n")}}, `config "inline": uid and gid ignored; the file is owned by root and readable`},
		{"uid with an owner-only mode", "configs:\n      - source: inline\n        uid: \"1000\"\n        mode: 0400",
			[]api.ConfigFile{{Target: "/inline", Mode: 0o400, Content: []byte("hello\n")}}, `cannot read it`},
		{"a reserved target is left out", "configs:\n      - source: inline\n        target: /tmp/app.ini\n      - nginx_conf",
			[]api.ConfigFile{{Target: "/nginx_conf", Content: []byte("server { listen 80; }\n")}}, `config "inline" ignored: target "/tmp/app.ini" is under /tmp`},
		{"the secrets directory is left out", "configs:\n      - source: inline\n        target: /run/secrets/x",
			nil, `which the platform manages`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  web:\n    image: nginx:1.27\n    ports: [80]\n    " + tc.configs + "\n" + top
			result, err := scanCompose(t, body, files...)
			if err != nil {
				t.Fatal(err)
			}
			if got := composeBuildWorkload(t, result, "web").ConfigFiles; !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("config files = %+v, want %+v", got, tc.want)
			}
			if tc.warning != "" && !containsWarning(result.Warnings, tc.warning) {
				t.Fatalf("warnings %q lack %q", result.Warnings, tc.warning)
			}
			if containsWarning(result.Warnings, "Compose configs are not mounted") {
				t.Fatalf("service configs still reported as unsupported: %q", result.Warnings)
			}
		})
	}
	for _, tc := range []struct {
		name, configs, want string
	}{
		{"undeclared config", "configs: [nope]", `config "nope" is not declared under the top-level configs`},
		{"not a list", "configs: inline", "configs must be a list"},
		{"entry without a source", "configs:\n      - target: /x", "configs entries must name a config"},
		{"relative target", "configs:\n      - source: inline\n        target: app.conf", "must be an absolute path"},
		{"unclean target", "configs:\n      - source: inline\n        target: /etc/../x", "must be a clean path"},
		{"same target twice", "configs:\n      - source: inline\n        target: /a\n      - source: nginx_conf\n        target: /a", `config target "/a" is declared twice`},
		{"target under another", "configs:\n      - source: inline\n        target: /a\n      - source: nginx_conf\n        target: /a/b", `config target "/a/b" is under config target "/a"`},
		{"invalid mode", "configs:\n      - source: inline\n        mode: \"rw\"", `mode "rw" must be octal permission bits`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := "services:\n  web:\n    image: nginx:1.27\n    " + tc.configs + "\n" + top
			if _, err := scanCompose(t, body, files...); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("too large", func(t *testing.T) {
		body := "services:\n  web:\n    image: nginx:1.27\n    configs: [big]\nconfigs:\n  big:\n    file: big.txt\n"
		_, err := scanCompose(t, body, "big.txt", strings.Repeat("x", api.ConfigFileMaxBytes+1))
		if err == nil || !strings.Contains(err.Error(), "the limit is") {
			t.Fatalf("err = %v, want a size limit error", err)
		}
	})
	t.Run("built services carry them", func(t *testing.T) {
		body := "services:\n  web:\n    build: .\n    ports: [3000]\n    configs: [inline]\n" + top
		result, err := scanCompose(t, body, append([]string{"Dockerfile", "FROM node:22\n"}, files...)...)
		if err != nil {
			t.Fatal(err)
		}
		want := []api.ConfigFile{{Target: "/inline", Content: []byte("hello\n")}}
		if got := composeBuildWorkload(t, result, "web").ConfigFiles; !reflect.DeepEqual(got, want) {
			t.Fatalf("config files = %+v, want %+v", got, want)
		}
	})
}

func TestComposeConfigDefinitionsInterpolate(t *testing.T) {
	body := "services:\n  web:\n    image: nginx:1.27\n    configs: [app, picked]\n" +
		"configs:\n  app:\n    content: \"listen ${PORT}; cost $$5\"\n  picked:\n    file: ./conf/${APP_ENV}.conf\n"
	result, err := scanCompose(t, body, ".env", "PORT=8080\nAPP_ENV=prod\n", "conf/prod.conf", "prod settings\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []api.ConfigFile{{Target: "/app", Content: []byte("listen 8080; cost $5")}, {Target: "/picked", Content: []byte("prod settings\n")}}
	if got := composeBuildWorkload(t, result, "web").ConfigFiles; !reflect.DeepEqual(got, want) {
		t.Fatalf("config files = %+v, want %+v", got, want)
	}
}

func TestComposeConfigsFromAnIncludedProject(t *testing.T) {
	root := "include: [svc/compose.yaml]\nservices:\n  web:\n    image: nginx:1.27\n    configs: [root_conf]\nconfigs:\n  root_conf:\n    content: root\n"
	included := "services:\n  api:\n    image: nginx:1.27\n    configs: [app_conf]\nconfigs:\n  app_conf:\n    file: ./app.conf\n  greeting:\n    content: \"hi ${NAME}\"\n"
	result, err := scanCompose(t, root, "svc/compose.yaml", included, "svc/app.conf", "api settings\n", "svc/.env", "NAME=svc\n")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := composeBuildWorkload(t, result, "api").ConfigFiles, []api.ConfigFile{{Target: "/app_conf", Content: []byte("api settings\n")}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("included config files = %+v, want %+v", got, want)
	}
	if got, want := composeBuildWorkload(t, result, "web").ConfigFiles, []api.ConfigFile{{Target: "/root_conf", Content: []byte("root")}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("root config files = %+v, want %+v", got, want)
	}
}

func TestPlanWorkloadCarriesTheConfigDigest(t *testing.T) {
	files := []api.ConfigFile{{Target: "/b", Content: []byte("2")}, {Target: "/a", Content: []byte("1")}}
	plan := PlanWorkload(Workload{Name: "web", ConfigFiles: files})
	if plan.ConfigFilesSHA256 == "" || plan.ConfigFilesSHA256 != api.ConfigFilesDigest(files) {
		t.Fatalf("plan digest = %q", plan.ConfigFilesSHA256)
	}
	rebuilt := Workload{Name: "web", ConfigFilesSHA256: plan.ConfigFilesSHA256}
	if rebuilt.ConfigDigest() != api.ConfigFilesDigest([]api.ConfigFile{files[1], files[0]}) {
		t.Fatal("a workload rebuilt from a plan has another digest")
	}
}

func TestMergeComposeReleaseConfigFiles(t *testing.T) {
	a := api.ConfigFile{Target: "/a", Content: []byte("a")}
	b := api.ConfigFile{Target: "/b", Mode: 0o400, Content: []byte("b")}
	got, err := mergeComposeReleaseConfigFiles([]api.ConfigFile{a}, []api.ConfigFile{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if want := []api.ConfigFile{a, b}; !reflect.DeepEqual(got, want) {
		t.Fatalf("merged = %+v, want %+v", got, want)
	}
	if _, err := mergeComposeReleaseConfigFiles([]api.ConfigFile{a}, []api.ConfigFile{{Target: "/a", Content: []byte("other")}}); err == nil {
		t.Fatal("conflicting declarations merged")
	}
}
