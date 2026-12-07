from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.postgres_migration_pull_request_status import (
    PostgresMigrationPullRequestStatus,
    check_postgres_migration_pull_request_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_migration_lock_probe import PostgresMigrationLockProbe
    from ..models.postgres_migration_lock_risk import PostgresMigrationLockRisk
    from ..models.postgres_migration_rehearsal import PostgresMigrationRehearsal
    from ..models.postgres_migration_traffic import PostgresMigrationTraffic
    from ..models.postgres_migration_traffic_budget import (
        PostgresMigrationTrafficBudget,
    )
    from ..models.postgres_migration_traffic_coverage import (
        PostgresMigrationTrafficCoverage,
    )
    from ..models.postgres_migration_traffic_setup import PostgresMigrationTrafficSetup
    from ..models.postgres_migration_traffic_workload import (
        PostgresMigrationTrafficWorkload,
    )
    from ..models.postgres_migration_writer_compatibility import (
        PostgresMigrationWriterCompatibility,
    )


T = TypeVar("T", bound="PostgresMigrationPullRequest")


@_attrs_define
class PostgresMigrationPullRequest:
    """Live commit-pair projection for one app's tracked GitHub pull request."""

    app: str
    """Slug of the app that tracks this pull request."""
    pr: int
    status: PostgresMigrationPullRequestStatus
    base_sha: str | Unset = UNSET
    """Current base branch commit when verified."""
    head_sha: str | Unset = UNSET
    """Current candidate commit when verified."""
    app_root: str | Unset = UNSET
    """Repository-relative app directory for the current completed run. The repository root is a dot."""
    code: str | Unset = UNSET
    run: PostgresMigrationRehearsal | Unset = UNSET
    """Sanitized managed rehearsal evidence with exact commit identities and temporary database cleanup state."""
    lock_risks: list[PostgresMigrationLockRisk] | Unset = UNSET
    """Optional advisory findings for the current verified pair."""
    lock_risks_truncated: bool | Unset = UNSET
    """Additional advisory findings were omitted."""
    lock_probe: PostgresMigrationLockProbe | Unset = UNSET
    """Outcome of a PostgreSQL index migration under a synthetic writer transaction."""
    traffic_setup: PostgresMigrationTrafficSetup | Unset = UNSET
    """Advisory activation status for the current PostgreSQL migration workload."""
    traffic: PostgresMigrationTraffic | Unset = UNSET
    """Baseline and overlapping runtime queries for one candidate migration file."""
    traffic_budget: PostgresMigrationTrafficBudget | Unset = UNSET
    """Decision for the sampled read and write against the required candidate migration files."""
    traffic_coverage: PostgresMigrationTrafficCoverage | Unset = UNSET
    """Coverage of the flagged migration files by the synthetic traffic probes."""
    traffic_workloads: list[PostgresMigrationTrafficWorkload] | Unset = UNSET
    """Named workload results on separate disposable databases for the current verified pair."""
    writer_compatibility: PostgresMigrationWriterCompatibility | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        app = self.app

        pr = self.pr

        status: str = self.status

        base_sha = self.base_sha

        head_sha = self.head_sha

        app_root = self.app_root

        code = self.code

        run: dict[str, Any] | Unset = UNSET
        if not isinstance(self.run, Unset):
            run = self.run.to_dict()

        lock_risks: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.lock_risks, Unset):
            lock_risks = []
            for lock_risks_item_data in self.lock_risks:
                lock_risks_item = lock_risks_item_data.to_dict()
                lock_risks.append(lock_risks_item)

        lock_risks_truncated = self.lock_risks_truncated

        lock_probe: dict[str, Any] | Unset = UNSET
        if not isinstance(self.lock_probe, Unset):
            lock_probe = self.lock_probe.to_dict()

        traffic_setup: dict[str, Any] | Unset = UNSET
        if not isinstance(self.traffic_setup, Unset):
            traffic_setup = self.traffic_setup.to_dict()

        traffic: dict[str, Any] | Unset = UNSET
        if not isinstance(self.traffic, Unset):
            traffic = self.traffic.to_dict()

        traffic_budget: dict[str, Any] | Unset = UNSET
        if not isinstance(self.traffic_budget, Unset):
            traffic_budget = self.traffic_budget.to_dict()

        traffic_coverage: dict[str, Any] | Unset = UNSET
        if not isinstance(self.traffic_coverage, Unset):
            traffic_coverage = self.traffic_coverage.to_dict()

        traffic_workloads: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.traffic_workloads, Unset):
            traffic_workloads = []
            for traffic_workloads_item_data in self.traffic_workloads:
                traffic_workloads_item = traffic_workloads_item_data.to_dict()
                traffic_workloads.append(traffic_workloads_item)

        writer_compatibility: dict[str, Any] | Unset = UNSET
        if not isinstance(self.writer_compatibility, Unset):
            writer_compatibility = self.writer_compatibility.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "app": app,
                "pr": pr,
                "status": status,
            }
        )
        if base_sha is not UNSET:
            field_dict["base_sha"] = base_sha
        if head_sha is not UNSET:
            field_dict["head_sha"] = head_sha
        if app_root is not UNSET:
            field_dict["app_root"] = app_root
        if code is not UNSET:
            field_dict["code"] = code
        if run is not UNSET:
            field_dict["run"] = run
        if lock_risks is not UNSET:
            field_dict["lock_risks"] = lock_risks
        if lock_risks_truncated is not UNSET:
            field_dict["lock_risks_truncated"] = lock_risks_truncated
        if lock_probe is not UNSET:
            field_dict["lock_probe"] = lock_probe
        if traffic_setup is not UNSET:
            field_dict["traffic_setup"] = traffic_setup
        if traffic is not UNSET:
            field_dict["traffic"] = traffic
        if traffic_budget is not UNSET:
            field_dict["traffic_budget"] = traffic_budget
        if traffic_coverage is not UNSET:
            field_dict["traffic_coverage"] = traffic_coverage
        if traffic_workloads is not UNSET:
            field_dict["traffic_workloads"] = traffic_workloads
        if writer_compatibility is not UNSET:
            field_dict["writer_compatibility"] = writer_compatibility

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_migration_lock_probe import PostgresMigrationLockProbe
        from ..models.postgres_migration_lock_risk import PostgresMigrationLockRisk
        from ..models.postgres_migration_rehearsal import PostgresMigrationRehearsal
        from ..models.postgres_migration_traffic import PostgresMigrationTraffic
        from ..models.postgres_migration_traffic_budget import (
            PostgresMigrationTrafficBudget,
        )
        from ..models.postgres_migration_traffic_coverage import (
            PostgresMigrationTrafficCoverage,
        )
        from ..models.postgres_migration_traffic_setup import (
            PostgresMigrationTrafficSetup,
        )
        from ..models.postgres_migration_traffic_workload import (
            PostgresMigrationTrafficWorkload,
        )
        from ..models.postgres_migration_writer_compatibility import (
            PostgresMigrationWriterCompatibility,
        )

        d = dict(src_dict)
        app = d.pop("app")

        pr = d.pop("pr")

        status = check_postgres_migration_pull_request_status(d.pop("status"))

        base_sha = d.pop("base_sha", UNSET)

        head_sha = d.pop("head_sha", UNSET)

        app_root = d.pop("app_root", UNSET)

        code = d.pop("code", UNSET)

        _run = d.pop("run", UNSET)
        run: PostgresMigrationRehearsal | Unset
        if isinstance(_run, Unset):
            run = UNSET
        else:
            run = PostgresMigrationRehearsal.from_dict(_run)

        _lock_risks = d.pop("lock_risks", UNSET)
        lock_risks: list[PostgresMigrationLockRisk] | Unset = UNSET
        if _lock_risks is not UNSET:
            lock_risks = []
            for lock_risks_item_data in _lock_risks:
                lock_risks_item = PostgresMigrationLockRisk.from_dict(lock_risks_item_data)

                lock_risks.append(lock_risks_item)

        lock_risks_truncated = d.pop("lock_risks_truncated", UNSET)

        _lock_probe = d.pop("lock_probe", UNSET)
        lock_probe: PostgresMigrationLockProbe | Unset
        if isinstance(_lock_probe, Unset):
            lock_probe = UNSET
        else:
            lock_probe = PostgresMigrationLockProbe.from_dict(_lock_probe)

        _traffic_setup = d.pop("traffic_setup", UNSET)
        traffic_setup: PostgresMigrationTrafficSetup | Unset
        if isinstance(_traffic_setup, Unset):
            traffic_setup = UNSET
        else:
            traffic_setup = PostgresMigrationTrafficSetup.from_dict(_traffic_setup)

        _traffic = d.pop("traffic", UNSET)
        traffic: PostgresMigrationTraffic | Unset
        if isinstance(_traffic, Unset):
            traffic = UNSET
        else:
            traffic = PostgresMigrationTraffic.from_dict(_traffic)

        _traffic_budget = d.pop("traffic_budget", UNSET)
        traffic_budget: PostgresMigrationTrafficBudget | Unset
        if isinstance(_traffic_budget, Unset):
            traffic_budget = UNSET
        else:
            traffic_budget = PostgresMigrationTrafficBudget.from_dict(_traffic_budget)

        _traffic_coverage = d.pop("traffic_coverage", UNSET)
        traffic_coverage: PostgresMigrationTrafficCoverage | Unset
        if isinstance(_traffic_coverage, Unset):
            traffic_coverage = UNSET
        else:
            traffic_coverage = PostgresMigrationTrafficCoverage.from_dict(_traffic_coverage)

        _traffic_workloads = d.pop("traffic_workloads", UNSET)
        traffic_workloads: list[PostgresMigrationTrafficWorkload] | Unset = UNSET
        if _traffic_workloads is not UNSET:
            traffic_workloads = []
            for traffic_workloads_item_data in _traffic_workloads:
                traffic_workloads_item = PostgresMigrationTrafficWorkload.from_dict(traffic_workloads_item_data)

                traffic_workloads.append(traffic_workloads_item)

        _writer_compatibility = d.pop("writer_compatibility", UNSET)
        writer_compatibility: PostgresMigrationWriterCompatibility | Unset
        if isinstance(_writer_compatibility, Unset):
            writer_compatibility = UNSET
        else:
            writer_compatibility = PostgresMigrationWriterCompatibility.from_dict(_writer_compatibility)

        postgres_migration_pull_request = cls(
            app=app,
            pr=pr,
            status=status,
            base_sha=base_sha,
            head_sha=head_sha,
            app_root=app_root,
            code=code,
            run=run,
            lock_risks=lock_risks,
            lock_risks_truncated=lock_risks_truncated,
            lock_probe=lock_probe,
            traffic_setup=traffic_setup,
            traffic=traffic,
            traffic_budget=traffic_budget,
            traffic_coverage=traffic_coverage,
            traffic_workloads=traffic_workloads,
            writer_compatibility=writer_compatibility,
        )

        postgres_migration_pull_request.additional_properties = d
        return postgres_migration_pull_request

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
