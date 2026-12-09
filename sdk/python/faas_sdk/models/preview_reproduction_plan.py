from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="PreviewReproductionPlan")


@_attrs_define
class PreviewReproductionPlan:
    """Local development handoff for a recorded single-app GitHub PR head. Configuration includes key names only."""

    preview_slug: str
    parent_app: str
    repo_full_name: str
    pr_number: int
    commit_sha: str
    source_root: str
    """Workload directory relative to the repository root. A dot means the root itself."""
    requirements_known: bool
    """Whether the service has a declaration report for this head."""
    required_keys: list[str]
    postgres_keys: list[str]
    """Required keys supplied by declared PostgreSQL bindings."""
    command: str
    """Run this local dev command from a clean matching checkout."""
    deployment_id: str | Unset = UNSET
    """The exact deployment if one exists for this head."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        preview_slug = self.preview_slug

        parent_app = self.parent_app

        repo_full_name = self.repo_full_name

        pr_number = self.pr_number

        commit_sha = self.commit_sha

        source_root = self.source_root

        requirements_known = self.requirements_known

        required_keys = self.required_keys

        postgres_keys = self.postgres_keys

        command = self.command

        deployment_id = self.deployment_id

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "preview_slug": preview_slug,
                "parent_app": parent_app,
                "repo_full_name": repo_full_name,
                "pr_number": pr_number,
                "commit_sha": commit_sha,
                "source_root": source_root,
                "requirements_known": requirements_known,
                "required_keys": required_keys,
                "postgres_keys": postgres_keys,
                "command": command,
            }
        )
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        preview_slug = d.pop("preview_slug")

        parent_app = d.pop("parent_app")

        repo_full_name = d.pop("repo_full_name")

        pr_number = d.pop("pr_number")

        commit_sha = d.pop("commit_sha")

        source_root = d.pop("source_root")

        requirements_known = d.pop("requirements_known")

        required_keys = cast(list[str], d.pop("required_keys"))

        postgres_keys = cast(list[str], d.pop("postgres_keys"))

        command = d.pop("command")

        deployment_id = d.pop("deployment_id", UNSET)

        preview_reproduction_plan = cls(
            preview_slug=preview_slug,
            parent_app=parent_app,
            repo_full_name=repo_full_name,
            pr_number=pr_number,
            commit_sha=commit_sha,
            source_root=source_root,
            requirements_known=requirements_known,
            required_keys=required_keys,
            postgres_keys=postgres_keys,
            command=command,
            deployment_id=deployment_id,
        )

        preview_reproduction_plan.additional_properties = d
        return preview_reproduction_plan

    @property
    def additional_keys(self) -> list[str]:
        return list(self.additional_properties.keys())

    def __getitem__(self, key: str) -> Any:
        return self.additional_properties[key]

    def __setitem__(self, key: str, value: Any) -> None:
        self.additional_properties[key] = value

    def __delitem__(self, key: str) -> None:
        del self.additional_properties[key]

    def __contains__(self, key: str) -> bool:
        return key in self.additional_properties
