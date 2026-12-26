# adr: 20261027090013 §12 — with build=true a task that has only a Dockerfile
# runs from a template that is built once, named after the content it was built
# from, however many trials need it.

import asyncio
import json
import os
from unittest import mock

import harbor_gregale.templates as templates

from test_environment import Trials

# A gregale CLI whose templates are files: "building" becomes ready when read.
CLI = """#!/bin/sh
echo "$@" >> "$STATE/calls"
name=$4
[ "$3" = publish ] && name=$6
case $3 in
get)
  if [ ! -e "$STATE/$name" ]; then echo '{"code":"sandbox_template_not_found"}'; exit 4; fi
  cat "$STATE/$name"
  echo '{"ready":true,"build":{"status":"live"}}' > "$STATE/$name";;
publish)
  if [ -e "$STATE/broken" ]; then echo "no such base image"; exit 1; fi
  sleep 0.2
  echo '{"ready":true,"build":{"status":"live"}}' > "$STATE/$name";;
esac
"""


class Templates(Trials):
    def setUp(self):
        super().setUp()
        (self.task / "Dockerfile").write_text("FROM x\nWORKDIR /app\n")
        self.state = self.tmp / "state"
        self.state.mkdir()
        cli = self.tmp / "bin" / "gregale"
        cli.parent.mkdir()
        cli.write_text(CLI)
        cli.chmod(0o755)
        for patch in (
            mock.patch.dict("os.environ", {"PATH": f"{cli.parent}:{os.environ['PATH']}", "STATE": str(self.state)}),
            mock.patch.object(templates, "POLL_S", 0.01),
        ):
            patch.start()
            self.addCleanup(patch.stop)

    def calls(self, verb):
        lines = (self.state / "calls").read_text().splitlines()
        return [line for line in lines if line.split()[2] == verb]

    async def trial(self):
        async with self.started({"docker_image": None, "workdir": None}, build=True):
            pass

    async def test_trials_share_one_build(self):
        await asyncio.gather(*(self.trial() for _ in range(3)))
        await self.trial()
        name = templates.template_name(self.task)
        self.assertEqual(self.calls("publish"), [f"sandbox template publish {self.task} --name {name} --dockerfile Dockerfile --wait-timeout 60m"])
        self.assertEqual([body["template"] for body in self.fake.created], [name] * 4)

    async def test_a_build_of_another_process_is_waited_for(self):
        name = templates.template_name(self.task)
        (self.state / name).write_text(json.dumps({"ready": False, "build": {"status": "building"}}))
        await self.trial()
        self.assertEqual((len(self.calls("get")), len(self.calls("publish"))), (2, 0))

    async def test_a_failed_build_is_tried_again_and_says_why(self):
        name = templates.template_name(self.task)
        (self.state / name).write_text(json.dumps({"ready": False, "build": {"status": "failed"}}))
        (self.state / "broken").touch()
        with self.assertRaisesRegex(templates.TemplateError, "no such base image"):
            await self.trial()
        self.assertEqual(self.fake.created, [])

    async def test_a_failed_lookup_builds_nothing(self):
        (self.state / templates.template_name(self.task)).write_text("not logged in")
        with self.assertRaisesRegex(templates.TemplateError, "not logged in"):
            await self.trial()
        self.assertEqual(self.calls("publish"), [])

    async def test_without_the_cli(self):
        with mock.patch.dict("os.environ", {"PATH": "/nonexistent"}):
            with self.assertRaisesRegex(templates.TemplateError, "install it"):
                await self.trial()

    async def test_an_image_or_a_named_template_is_not_built(self):
        async with self.started(build=True):
            pass
        async with self.started({"docker_image": None}, build=True, template="mine"):
            pass
        self.assertFalse((self.state / "calls").exists())
        self.assertEqual(self.fake.created[1]["template"], "mine")

    def test_the_name_follows_the_content(self):
        names = [templates.template_name(self.task)]
        (self.task / "Dockerfile").touch()
        self.assertEqual(templates.template_name(self.task), names[0])
        for change in (
            lambda: (self.task / "data").write_text("a"),
            lambda: (self.task / "data").write_text("b"),
            lambda: (self.task / "data").chmod(0o755),
            lambda: (self.task / "data").rename(self.task / "other"),
            lambda: (self.task / "link").symlink_to("other"),
        ):
            change()
            names.append(templates.template_name(self.task))
        self.assertEqual(len(set(names)), len(names))
        self.assertRegex(names[0], r"^harbor-[0-9a-f]{20}$")
