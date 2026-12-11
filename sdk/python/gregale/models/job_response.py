from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.job_response_image_materialization_status import (
    JobResponseImageMaterializationStatus,
    check_job_response_image_materialization_status,
)
from ..models.job_response_kind import JobResponseKind, check_job_response_kind
from ..models.job_response_status import JobResponseStatus, check_job_response_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.failure_rules import FailureRules
    from ..models.job_prefix_input import JobPrefixInput
    from ..models.job_response_env_overrides import JobResponseEnvOverrides
    from ..models.schedule_policy import SchedulePolicy


T = TypeVar("T", bound="JobResponse")


@_attrs_define
class JobResponse:
    """Wire projection of state.Job."""

    id: UUID
    account_id: UUID
    name: str
    kind: JobResponseKind
    image_ref: str
    image_materialization_status: JobResponseImageMaterializationStatus
    command: list[str]
    ram_mb: int
    task_timeout_sec: int
    max_parallelism: int
    retry_max: int
    status: JobResponseStatus
    created_at: datetime.datetime
    updated_at: datetime.datetime
    schedule: str | Unset = UNSET
    """Recurring five-field cron expression, when configured."""
    timezone: str | Unset = UNSET
    """IANA timezone used to evaluate the recurring schedule."""
    input_prefix: JobPrefixInput | Unset = UNSET
    """A bucket prefix a run, or a job's runs, list (ADR-20261211103408)."""
    last_scheduled_at: datetime.datetime | Unset = UNSET
    """Most recent scheduled occurrence that created a run."""
    schedule_policy: SchedulePolicy | Unset = UNSET
    """Versioned recurring-work scheduling policy for Jobs and both HTTP and command Crons. HTTP replace waits for
    a prior dispatched request to complete because the scheduler has no stop acknowledgement for a request already
    delivered to the app."""
    failure_rules: FailureRules | Unset = UNSET
    """Versioned explicit classification policy for failed Job partitions, command-Cron executions, and HTTP Cron
    outcome codes. HTTP status is not a business outcome matcher."""
    image_resolved_digest: str | Unset = UNSET
    """Immutable OCI manifest digest selected from image_ref."""
    image_storage_key: str | Unset = UNSET
    """Canonical ext4 artifact key consumed by the VM manager."""
    image_materialization_error: str | Unset = UNSET
    """Actionable pull/build failure when materialization_status is failed."""
    image_materialized_at: datetime.datetime | Unset = UNSET
    env_overrides: JobResponseEnvOverrides | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        account_id = str(self.account_id)

        name = self.name

        kind: str = self.kind

        image_ref = self.image_ref

        image_materialization_status: str = self.image_materialization_status

        command = self.command

        ram_mb = self.ram_mb

        task_timeout_sec = self.task_timeout_sec

        max_parallelism = self.max_parallelism

        retry_max = self.retry_max

        status: str = self.status

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        schedule = self.schedule

        timezone = self.timezone

        input_prefix: dict[str, Any] | Unset = UNSET
        if not isinstance(self.input_prefix, Unset):
            input_prefix = self.input_prefix.to_dict()

        last_scheduled_at: str | Unset = UNSET
        if not isinstance(self.last_scheduled_at, Unset):
            last_scheduled_at = self.last_scheduled_at.isoformat()

        schedule_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.schedule_policy, Unset):
            schedule_policy = self.schedule_policy.to_dict()

        failure_rules: dict[str, Any] | Unset = UNSET
        if not isinstance(self.failure_rules, Unset):
            failure_rules = self.failure_rules.to_dict()

        image_resolved_digest = self.image_resolved_digest

        image_storage_key = self.image_storage_key

        image_materialization_error = self.image_materialization_error

        image_materialized_at: str | Unset = UNSET
        if not isinstance(self.image_materialized_at, Unset):
            image_materialized_at = self.image_materialized_at.isoformat()

        env_overrides: dict[str, Any] | Unset = UNSET
        if not isinstance(self.env_overrides, Unset):
            env_overrides = self.env_overrides.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "account_id": account_id,
                "name": name,
                "kind": kind,
                "image_ref": image_ref,
                "image_materialization_status": image_materialization_status,
                "command": command,
                "ram_mb": ram_mb,
                "task_timeout_sec": task_timeout_sec,
                "max_parallelism": max_parallelism,
                "retry_max": retry_max,
                "status": status,
                "created_at": created_at,
                "updated_at": updated_at,
            }
        )
        if schedule is not UNSET:
            field_dict["schedule"] = schedule
        if timezone is not UNSET:
            field_dict["timezone"] = timezone
        if input_prefix is not UNSET:
            field_dict["input_prefix"] = input_prefix
        if last_scheduled_at is not UNSET:
            field_dict["last_scheduled_at"] = last_scheduled_at
        if schedule_policy is not UNSET:
            field_dict["schedule_policy"] = schedule_policy
        if failure_rules is not UNSET:
            field_dict["failure_rules"] = failure_rules
        if image_resolved_digest is not UNSET:
            field_dict["image_resolved_digest"] = image_resolved_digest
        if image_storage_key is not UNSET:
            field_dict["image_storage_key"] = image_storage_key
        if image_materialization_error is not UNSET:
            field_dict["image_materialization_error"] = image_materialization_error
        if image_materialized_at is not UNSET:
            field_dict["image_materialized_at"] = image_materialized_at
        if env_overrides is not UNSET:
            field_dict["env_overrides"] = env_overrides

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.failure_rules import FailureRules
        from ..models.job_prefix_input import JobPrefixInput
        from ..models.job_response_env_overrides import JobResponseEnvOverrides
        from ..models.schedule_policy import SchedulePolicy

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        account_id = UUID(d.pop("account_id"))

        name = d.pop("name")

        kind = check_job_response_kind(d.pop("kind"))

        image_ref = d.pop("image_ref")

        image_materialization_status = check_job_response_image_materialization_status(
            d.pop("image_materialization_status")
        )

        command = cast(list[str], d.pop("command"))

        ram_mb = d.pop("ram_mb")

        task_timeout_sec = d.pop("task_timeout_sec")

        max_parallelism = d.pop("max_parallelism")

        retry_max = d.pop("retry_max")

        status = check_job_response_status(d.pop("status"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        schedule = d.pop("schedule", UNSET)

        timezone = d.pop("timezone", UNSET)

        _input_prefix = d.pop("input_prefix", UNSET)
        input_prefix: JobPrefixInput | Unset
        if isinstance(_input_prefix, Unset):
            input_prefix = UNSET
        else:
            input_prefix = JobPrefixInput.from_dict(_input_prefix)

        _last_scheduled_at = d.pop("last_scheduled_at", UNSET)
        last_scheduled_at: datetime.datetime | Unset
        if isinstance(_last_scheduled_at, Unset):
            last_scheduled_at = UNSET
        else:
            last_scheduled_at = datetime.datetime.fromisoformat(_last_scheduled_at)

        _schedule_policy = d.pop("schedule_policy", UNSET)
        schedule_policy: SchedulePolicy | Unset
        if isinstance(_schedule_policy, Unset):
            schedule_policy = UNSET
        else:
            schedule_policy = SchedulePolicy.from_dict(_schedule_policy)

        _failure_rules = d.pop("failure_rules", UNSET)
        failure_rules: FailureRules | Unset
        if isinstance(_failure_rules, Unset):
            failure_rules = UNSET
        else:
            failure_rules = FailureRules.from_dict(_failure_rules)

        image_resolved_digest = d.pop("image_resolved_digest", UNSET)

        image_storage_key = d.pop("image_storage_key", UNSET)

        image_materialization_error = d.pop("image_materialization_error", UNSET)

        _image_materialized_at = d.pop("image_materialized_at", UNSET)
        image_materialized_at: datetime.datetime | Unset
        if isinstance(_image_materialized_at, Unset):
            image_materialized_at = UNSET
        else:
            image_materialized_at = datetime.datetime.fromisoformat(_image_materialized_at)

        _env_overrides = d.pop("env_overrides", UNSET)
        env_overrides: JobResponseEnvOverrides | Unset
        if isinstance(_env_overrides, Unset):
            env_overrides = UNSET
        else:
            env_overrides = JobResponseEnvOverrides.from_dict(_env_overrides)

        job_response = cls(
            id=id,
            account_id=account_id,
            name=name,
            kind=kind,
            image_ref=image_ref,
            image_materialization_status=image_materialization_status,
            command=command,
            ram_mb=ram_mb,
            task_timeout_sec=task_timeout_sec,
            max_parallelism=max_parallelism,
            retry_max=retry_max,
            status=status,
            created_at=created_at,
            updated_at=updated_at,
            schedule=schedule,
            timezone=timezone,
            input_prefix=input_prefix,
            last_scheduled_at=last_scheduled_at,
            schedule_policy=schedule_policy,
            failure_rules=failure_rules,
            image_resolved_digest=image_resolved_digest,
            image_storage_key=image_storage_key,
            image_materialization_error=image_materialization_error,
            image_materialized_at=image_materialized_at,
            env_overrides=env_overrides,
        )

        job_response.additional_properties = d
        return job_response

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
