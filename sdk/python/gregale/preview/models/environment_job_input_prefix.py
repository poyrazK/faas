from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar, cast

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="EnvironmentJobInputPrefix")


@_attrs_define
class EnvironmentJobInputPrefix:
    """A bucket prefix every scheduled run lists (preview). Each selected object becomes a task input, and tasks read the
    bucket and write the output prefix through a run-scoped credential. Gregale resolves the bucket when the
    environment's workloads have deployed; the release doesn't activate until it resolves.

    """

    bucket: str
    """The bucket's name."""
    workload: str | Unset = UNSET
    """The workload whose app owns the bucket. Empty means the scheduled workload itself."""
    scope: str | Unset = UNSET
    """The bucket's scope within that app. Defaults to the environment's slug, the scope the environment's
    deployments create their buckets in."""
    prefix: str | Unset = UNSET
    """Key prefix to list; empty lists the whole bucket."""
    include: list[str] | Unset = UNSET
    """Key globs, relative to the prefix, that select objects. `*` and `?` stay within one segment; `**` crosses
    segments."""
    min_size: int | Unset = UNSET
    """Smallest object size in bytes, inclusive."""
    max_size: int | Unset = UNSET
    """Largest object size in bytes, inclusive."""
    modified_after: datetime.datetime | Unset = UNSET
    """Objects last modified at or before this time are skipped."""
    skip_if_exists: str | Unset = UNSET
    """Output key template ({key} {dir} {name} {stem} {ext}); an object whose output exists gets no task."""
    per_task: int | Unset = 1
    """Objects per task."""
    output_prefix: str | Unset = UNSET
    """The only key prefix the run's credential may write."""
    presign: bool | Unset = UNSET
    """Give each scheduled task's object list presigned GET URLs."""
    incremental: bool | Unset = UNSET
    """List only objects modified since the job's last successful prefix run."""

    def to_dict(self) -> dict[str, Any]:
        bucket = self.bucket

        workload = self.workload

        scope = self.scope

        prefix = self.prefix

        include: list[str] | Unset = UNSET
        if not isinstance(self.include, Unset):
            include = self.include

        min_size = self.min_size

        max_size = self.max_size

        modified_after: str | Unset = UNSET
        if not isinstance(self.modified_after, Unset):
            modified_after = self.modified_after.isoformat()

        skip_if_exists = self.skip_if_exists

        per_task = self.per_task

        output_prefix = self.output_prefix

        presign = self.presign

        incremental = self.incremental

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "bucket": bucket,
            }
        )
        if workload is not UNSET:
            field_dict["workload"] = workload
        if scope is not UNSET:
            field_dict["scope"] = scope
        if prefix is not UNSET:
            field_dict["prefix"] = prefix
        if include is not UNSET:
            field_dict["include"] = include
        if min_size is not UNSET:
            field_dict["min_size"] = min_size
        if max_size is not UNSET:
            field_dict["max_size"] = max_size
        if modified_after is not UNSET:
            field_dict["modified_after"] = modified_after
        if skip_if_exists is not UNSET:
            field_dict["skip_if_exists"] = skip_if_exists
        if per_task is not UNSET:
            field_dict["per_task"] = per_task
        if output_prefix is not UNSET:
            field_dict["output_prefix"] = output_prefix
        if presign is not UNSET:
            field_dict["presign"] = presign
        if incremental is not UNSET:
            field_dict["incremental"] = incremental

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        bucket = d.pop("bucket")

        workload = d.pop("workload", UNSET)

        scope = d.pop("scope", UNSET)

        prefix = d.pop("prefix", UNSET)

        include = cast(list[str], d.pop("include", UNSET))

        min_size = d.pop("min_size", UNSET)

        max_size = d.pop("max_size", UNSET)

        _modified_after = d.pop("modified_after", UNSET)
        modified_after: datetime.datetime | Unset
        if isinstance(_modified_after, Unset):
            modified_after = UNSET
        else:
            modified_after = datetime.datetime.fromisoformat(_modified_after)

        skip_if_exists = d.pop("skip_if_exists", UNSET)

        per_task = d.pop("per_task", UNSET)

        output_prefix = d.pop("output_prefix", UNSET)

        presign = d.pop("presign", UNSET)

        incremental = d.pop("incremental", UNSET)

        environment_job_input_prefix = cls(
            bucket=bucket,
            workload=workload,
            scope=scope,
            prefix=prefix,
            include=include,
            min_size=min_size,
            max_size=max_size,
            modified_after=modified_after,
            skip_if_exists=skip_if_exists,
            per_task=per_task,
            output_prefix=output_prefix,
            presign=presign,
            incremental=incremental,
        )

        return environment_job_input_prefix
