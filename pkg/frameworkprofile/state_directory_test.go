package frameworkprofile

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestStateDirectoryWarning(t *testing.T) {
	tests := []struct {
		name       string
		dockerfile string
		dir        string // "" = no warning
	}{
		{name: "mkdir /data", dockerfile: "FROM python:3.12-slim\nRUN mkdir /data\nCMD [\"python\", \"app.py\"]\n", dir: "/data"},
		{name: "mkdir -p in a chain", dockerfile: "FROM node:22\nRUN apt-get update && mkdir -p /app /data/uploads\n", dir: "/data/uploads"},
		{name: "continued RUN line", dockerfile: "FROM node:22\nRUN npm ci \\\n  && mkdir -p /db\n", dir: "/db"},
		{name: "WORKDIR", dockerfile: "FROM golang:1.25\nWORKDIR /data\n", dir: "/data"},
		{name: "ENV value", dockerfile: "FROM python:3.12\nENV SQLITE_PATH=/data/app.db\n", dir: "/data/app.db"},
		{name: "quoted exec form", dockerfile: "FROM python:3.12\nRUN [\"mkdir\", \"-p\", \"/var/lib/postgresql/data\"]\n", dir: "/var/lib/postgresql/data"},
		{name: "lowercase instruction", dockerfile: "from python:3.12\nrun mkdir /data\n", dir: "/data"},
		{name: "builder stage only", dockerfile: "FROM node:22 AS build\nRUN mkdir /data && npm run build\nFROM node:22-slim\nCOPY --from=build /app/dist /app\n"},
		{name: "relative data dir", dockerfile: "FROM python:3.12\nWORKDIR /app\nRUN mkdir data\n"},
		{name: "path that only starts with data", dockerfile: "FROM python:3.12\nRUN mkdir /database /dbx /app/data\n"},
		{name: "URL path", dockerfile: "FROM python:3.12\nRUN curl -fsSL https://example.com/data -o /tmp/seed\n"},
		{name: "comment", dockerfile: "FROM python:3.12\n# RUN mkdir /data\nCMD [\"python\"]\n"},
		{name: "scratch path", dockerfile: "FROM python:3.12\nRUN mkdir -p /tmp/cache\n"},
		{name: "warn-level daemon dir is left to the runtime check", dockerfile: "FROM debian:12\nRUN mkdir -p /var/lib/redis\n"},
		{name: "EXPOSE and CMD are not data instructions", dockerfile: "FROM python:3.12\nCMD [\"serve\", \"--root\", \"/data\"]\n"},
		{name: "removing a directory", dockerfile: "FROM python:3.12\nRUN rm -rf /data /var/lib/apt/lists/*\n"},
		{name: "removing by full path and exec form", dockerfile: "FROM python:3.12\nRUN /bin/rm -rf /db\nRUN [\"rmdir\", \"/data\"]\n"},
		{name: "test before create", dockerfile: "FROM python:3.12\nRUN [ -d /data ] || mkdir /data\n", dir: "/data"},
		{name: "test alone", dockerfile: "FROM python:3.12\nRUN test -d /data && echo present\n"},
		{name: "remove then create", dockerfile: "FROM python:3.12\nRUN rm -rf /data && sudo mkdir -p /data/files\n", dir: "/data/files"},
		{name: "assignment ahead of the command", dockerfile: "FROM python:3.12\nRUN DEBIAN_FRONTEND=noninteractive rm -rf /data\n"},
		{name: "chown keeps the directory", dockerfile: "FROM python:3.12\nRUN chown app:app /data\n", dir: "/data"},
		{name: "COPY from another stage's /data", dockerfile: "FROM node:22 AS build\nRUN npm run build\nFROM node:22-slim\nCOPY --from=build /data/out /srv/www\n"},
		{name: "ADD source under /data", dockerfile: "FROM python:3.12\nADD /data/seed.tar /app/\n"},
		{name: "COPY into /data", dockerfile: "FROM python:3.12\nCOPY --chown=app:app seed/ /data/seed/\n", dir: "/data/seed"},
		{name: "COPY exec form into /db", dockerfile: "FROM python:3.12\nCOPY [\"schema.sql\", \"/db/schema.sql\"]\n", dir: "/db/schema.sql"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := stateDirectoryWarning(tc.dockerfile)
			if ok != (tc.dir != "") {
				t.Fatalf("warned = %t, want %t (%+v)", ok, tc.dir != "", got)
			}
			if !ok {
				return
			}
			if got.Code != "local_state_directory" || len(got.Sources) != 1 || got.Sources[0] != "Dockerfile" {
				t.Fatalf("warning = %+v", got)
			}
			for _, want := range []string{
				"the Dockerfile uses " + tc.dir + ".",
				"lost when it parks or redeploys",
				"`gregale add postgres --app <app>`, Hobby plan and up",
				"`gregale add bucket <name> --app <app>`",
			} {
				if !strings.Contains(got.Message, want) {
					t.Errorf("message missing %q: %s", want, got.Message)
				}
			}
		})
	}
}

func TestAnalyzeWarnsAboutADockerfileDataDirectory(t *testing.T) {
	profile, err := Analyze(fstest.MapFS{
		"Dockerfile": {Data: []byte("FROM python:3.12-slim\nWORKDIR /app\nCOPY . .\nRUN mkdir /data\nCMD [\"python\", \"app.py\"]\n")},
		"app.py":     {Data: []byte("print('hi')\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, warning := range profile.Warnings {
		if warning.Code == "local_state_directory" {
			return
		}
	}
	t.Fatalf("no local_state_directory warning: %+v", profile.Warnings)
}
