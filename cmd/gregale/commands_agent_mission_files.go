package main

// ADR-20261225073835 slice 4: `gregale agent mission task attach, download,
// detach`: files on mission tasks.
import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
)

// missionFileArgs reads [<mission-id>] [<number>] <name>.... Inside `task run`
// the mission and task come from the environment when left out.
func missionFileArgs(args []string) (mission string, number int, names []string, ok bool) {
	mission, task := os.Getenv(envMissionID), os.Getenv(envMissionTask)
	if len(args) > 0 {
		if _, err := uuid.Parse(args[0]); err == nil {
			mission, task, args = args[0], "", args[1:]
		}
	}
	if len(args) > 0 {
		if _, err := strconv.Atoi(strings.TrimPrefix(args[0], "#")); err == nil {
			task, args = args[0], args[1:]
		}
	}
	number, err := strconv.Atoi(strings.TrimPrefix(task, "#"))
	if _, badID := uuid.Parse(mission); badID != nil || err != nil || number < 1 {
		return "", 0, nil, false
	}
	return mission, number, args, true
}

func cmdAgentMissionFiles(verb string, args []string, f missionTaskFlags) int {
	mission, number, names, ok := missionFileArgs(args)
	if !ok || verb == "attach" && len(names) == 0 || verb == "detach" && len(names) != 1 {
		PrintUsage(os.Stderr, missionTaskUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch verb {
	case "attach":
		return missionFilesAttach(ctx, client, mission, number, names, f.as)
	case "download":
		return missionFilesDownload(ctx, client, mission, number, names, f.dir)
	}
	if err := client.RemoveAgentMissionFile(ctx, mission, number, names[0], f.as); err != nil {
		return printErr("Could not remove the file", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"task": number, "removed": names[0]}))
	}
	_, _ = fmt.Fprintf(osStdout, "Removed %s from #%d.\n", terminalSafe(names[0]), number)
	return 0
}

func missionFilesAttach(ctx context.Context, client *api.Client, mission string, number int, paths []string, as string) int {
	out := []api.AgentMissionFile{}
	for _, path := range paths {
		content, err := readFileUpTo(path, api.AgentArtifactMaxBytes)
		if err == nil && len(content) == 0 {
			err = fmt.Errorf("%s is empty", path)
		}
		if err != nil {
			return printErr("Could not read the file", err)
		}
		f, err := client.AttachAgentMissionFile(ctx, mission, number, filepath.Base(path), as, content)
		if err != nil {
			return printErr("Could not attach "+path, err)
		}
		out = append(out, f)
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStdout, "Attached %s (%s) to #%d.\n", terminalSafe(f.Name), api.FileSizeText(f.Bytes), f.Task)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"files": out}))
	}
	return 0
}

type savedMissionFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func missionFilesDownload(ctx context.Context, client *api.Client, mission string, number int, names []string, dir string) int {
	if len(names) == 0 {
		t, err := client.GetAgentMissionTask(ctx, mission, number)
		if err != nil {
			return printErr("Could not read the task", err)
		}
		for _, f := range t.Files {
			if f.Task == number {
				names = append(names, f.Name)
			}
		}
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return printErr("Could not make the folder", err)
	}
	saved := []savedMissionFile{}
	for _, name := range names {
		content, err := client.DownloadAgentMissionFile(ctx, mission, number, name)
		if err != nil {
			return printErr("Could not download "+name, err)
		}
		path, err := saveMissionFile(dir, name, content)
		if err != nil {
			return printErr("Could not save "+name, err)
		}
		saved = append(saved, savedMissionFile{Name: name, Path: path})
		if !jsonOutput {
			_, _ = fmt.Fprintf(osStdout, "Saved %s (%s).\n", terminalSafe(path), api.FileSizeText(int64(len(content))))
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"files": saved}))
	}
	if len(saved) == 0 {
		_, _ = fmt.Fprintf(osStdout, "#%d has no files.\n", number)
	}
	return 0
}

// saveMissionFile writes a new file. Someone else chose the name, so it may
// not leave the folder or be hidden.
func saveMissionFile(dir, name string, content []byte) (string, error) {
	if name != filepath.Base(name) || !filepath.IsLocal(name) || strings.HasPrefix(name, ".") || strings.ContainsAny(name, `/\`) {
		return "", errors.New("it is not a plain file name")
	}
	path := filepath.Join(dir, name)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- a checked name in the folder the caller chose
	if err != nil {
		return "", err
	}
	_, err = file.Write(content)
	return path, errors.Join(err, file.Close())
}
