package main

import (
	"regexp"
	"strings"
	"testing"
)

// A platform release rolls the database nodes after the compute fleet and
// fails when they do not take it: no release reached them before, so their
// daemons stayed on whatever an operator last installed by hand.
func TestCDPlatformRollsDatabaseNodesAfterCompute(t *testing.T) {
	platform := readWorkflow(t, "cd-platform.yml")
	_, after, found := strings.Cut(platform, "\n  database:\n")
	if !found {
		t.Fatal("cd-platform has no database stage")
	}
	stage, _, _ := strings.Cut(after, "\n  verify:\n")
	for _, want := range []string{
		"needs: [compute]", "needs.compute.result == 'success'",
		"uses: ./.github/workflows/cd-database.yml", "release_tag: ${{ inputs.release_tag }}", "secrets: inherit",
	} {
		if !strings.Contains(stage, want) {
			t.Errorf("database stage is missing %q", want)
		}
	}
	if !strings.Contains(platform, `"$DATABASE_RESULT" != "success"`) {
		t.Error("a failed database rollout does not fail the release")
	}
}

// The rollout runs without the operator's variables, so it must not run a
// role that renders configuration from them (archive credentials, the public
// certificate), and must stop at the first node that fails.
func TestDatabaseReleaseReplacesBinariesOnly(t *testing.T) {
	workflow := readWorkflow(t, "cd-database.yml")
	if !strings.Contains(workflow, "deploy/ansible/database_node_release.yml") || strings.Contains(workflow, "deploy/ansible/database_node.yml") {
		t.Error("cd-database must run the binaries-only play, never the full converge")
	}
	for _, want := range []string{
		"StrictHostKeyChecking=yes", `/cosign" verify-blob`, "if: needs.plan.outputs.rollout == 'true'",
		// The pointer file holds comments; only the script reads it right.
		`template="$(bash scripts/release-template.sh)"`,
	} {
		if !strings.Contains(workflow, want) {
			t.Errorf("cd-database is missing %q", want)
		}
	}
	play := readRepoFile(t, "deploy", "ansible", "database_node_release.yml")
	for _, want := range []string{"serial: 1\n", "any_errors_fatal: true\n", "rescue:\n"} {
		if !strings.Contains(play, want) {
			t.Errorf("database_node_release.yml is missing %q", want)
		}
	}
	if regexp.MustCompile(`(?m)^  roles:`).MatchString(play) {
		t.Error("database_node_release.yml runs whole roles")
	}
	steps := regexp.MustCompile(`tasks_from: (\S+)`).FindAllStringSubmatch(play, -1)
	if len(steps) != strings.Count(play, "include_role:") || len(steps) == 0 {
		t.Errorf("database_node_release.yml includes a role without naming its tasks: %v", steps)
	}
	for _, step := range steps {
		if step[1] != "release_stage.yml" && step[1] != "release_activate.yml" {
			t.Errorf("database_node_release.yml runs %s", step[1])
		}
	}
}

// The canonical tarball is flat, so it unpacks into the release's bin/, where
// the units look. It used to unpack one directory up.
func TestDatabaseNodeUnpacksTheReleaseIntoBin(t *testing.T) {
	stage := readRepoFile(t, "deploy", "ansible", "roles", "database_node", "tasks", "release_stage.yml")
	if !strings.Contains(stage, `dest: "/opt/faas/releases/.staging-{{ database_node_release_git_sha }}/bin"`) {
		t.Error("the release is not unpacked into its bin directory")
	}
	if !strings.Contains(stage, "loop: [vmmd, pgproxyd, dbbackupd, init]") {
		t.Error("a release without the database daemons is not refused")
	}
}

// An unpack that was cut short must not pass for a complete release: vmmd is
// in the tarball before the other daemons, so its presence proves nothing.
func TestDatabaseNodeReleaseAppearsWholeOrNotAtAll(t *testing.T) {
	stage := readRepoFile(t, "deploy", "ansible", "roles", "database_node", "tasks", "release_stage.yml")
	if strings.Contains(stage, "creates:") {
		t.Error("one unpacked file stands for the whole release")
	}
	last := -1
	for _, want := range []string{
		"when: not database_node_release_dir.stat.exists", "state: absent", "ansible.builtin.unarchive:",
		"sync -f", `mv --no-target-directory "$staging" "$release"`, "loop: [vmmd, pgproxyd, dbbackupd, init]",
	} {
		at := strings.Index(stage, want)
		if at <= last {
			t.Fatalf("%q is missing or out of order", want)
		}
		last = at
	}
}
