from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.project_environment_promotion_status_response_rollback_status import (
    ProjectEnvironmentPromotionStatusResponseRollbackStatus,
    check_project_environment_promotion_status_response_rollback_status,
)
from ..models.project_environment_promotion_status_response_status import (
    ProjectEnvironmentPromotionStatusResponseStatus,
    check_project_environment_promotion_status_response_status,
)
from ..models.project_environment_promotion_status_response_verification_status import (
    ProjectEnvironmentPromotionStatusResponseVerificationStatus,
    check_project_environment_promotion_status_response_verification_status,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.postgres_promotion_query_capture import PostgresPromotionQueryCapture
    from ..models.project_environment_promotion_release_graph_response import (
        ProjectEnvironmentPromotionReleaseGraphResponse,
    )
    from ..models.project_environment_promotion_status_workload_response import (
        ProjectEnvironmentPromotionStatusWorkloadResponse,
    )
    from ..models.project_promotion_backup_receipt import ProjectPromotionBackupReceipt
    from ..models.project_promotion_health import ProjectPromotionHealth
    from ..models.project_promotion_postgres_schema_receipt import (
        ProjectPromotionPostgresSchemaReceipt,
    )
    from ..models.project_promotion_postgres_writer_receipt import (
        ProjectPromotionPostgresWriterReceipt,
    )


T = TypeVar("T", bound="ProjectEnvironmentPromotionStatusResponse")


@_attrs_define
class ProjectEnvironmentPromotionStatusResponse:
    """Durable status for a project environment promotion operation."""

    promotion_id: str
    project_slug: str
    from_environment: str
    to_environment: str
    promotion_hash: str
    status: ProjectEnvironmentPromotionStatusResponseStatus
    created_at: datetime.datetime
    updated_at: datetime.datetime
    workloads: list[ProjectEnvironmentPromotionStatusWorkloadResponse]
    postgres_query_capture: PostgresPromotionQueryCapture | Unset = UNSET
    """ Historical database-wide query evidence saved for one exact promotion. Available with account-wide
    PostgreSQL read access until expires_at. """
    schema_receipt: ProjectPromotionPostgresSchemaReceipt | Unset = UNSET
    """Durable schema observations from admission and queued dispatch for the approved manifest."""
    writer_receipt: ProjectPromotionPostgresWriterReceipt | Unset = UNSET
    """Retained writer checks from admission and queued dispatch. Requires PostgreSQL read access."""
    backup_receipt: ProjectPromotionBackupReceipt | Unset = UNSET
    """Recorded portable backup evidence from promotion admission. Visible with PostgreSQL read access."""
    health: ProjectPromotionHealth | Unset = UNSET
    """ Durable destination health checkpoint. Includes counts only, without challenge tokens, credentials or
    response bodies. """
    sync_config: bool | Unset = UNSET
    """Config sync was enabled for this promotion."""
    error: str | Unset = UNSET
    completed_at: datetime.datetime | Unset = UNSET
    rollback_status: ProjectEnvironmentPromotionStatusResponseRollbackStatus | Unset = UNSET
    rollback_error: str | Unset = UNSET
    rollback_started_at: datetime.datetime | Unset = UNSET
    rollback_completed_at: datetime.datetime | Unset = UNSET
    verification_status: ProjectEnvironmentPromotionStatusResponseVerificationStatus | Unset = UNSET
    verification_error: str | Unset = UNSET
    verification_started_at: datetime.datetime | Unset = UNSET
    verification_completed_at: datetime.datetime | Unset = UNSET
    release_graph: ProjectEnvironmentPromotionReleaseGraphResponse | Unset = UNSET
    """Immutable graph identities involved in a graph-aware promotion and rollback."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        promotion_id = self.promotion_id

        project_slug = self.project_slug

        from_environment = self.from_environment

        to_environment = self.to_environment

        promotion_hash = self.promotion_hash

        status: str = self.status

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        workloads = []
        for workloads_item_data in self.workloads:
            workloads_item = workloads_item_data.to_dict()
            workloads.append(workloads_item)

        postgres_query_capture: dict[str, Any] | Unset = UNSET
        if not isinstance(self.postgres_query_capture, Unset):
            postgres_query_capture = self.postgres_query_capture.to_dict()

        schema_receipt: dict[str, Any] | Unset = UNSET
        if not isinstance(self.schema_receipt, Unset):
            schema_receipt = self.schema_receipt.to_dict()

        writer_receipt: dict[str, Any] | Unset = UNSET
        if not isinstance(self.writer_receipt, Unset):
            writer_receipt = self.writer_receipt.to_dict()

        backup_receipt: dict[str, Any] | Unset = UNSET
        if not isinstance(self.backup_receipt, Unset):
            backup_receipt = self.backup_receipt.to_dict()

        health: dict[str, Any] | Unset = UNSET
        if not isinstance(self.health, Unset):
            health = self.health.to_dict()

        sync_config = self.sync_config

        error = self.error

        completed_at: str | Unset = UNSET
        if not isinstance(self.completed_at, Unset):
            completed_at = self.completed_at.isoformat()

        rollback_status: str | Unset = UNSET
        if not isinstance(self.rollback_status, Unset):
            rollback_status = self.rollback_status

        rollback_error = self.rollback_error

        rollback_started_at: str | Unset = UNSET
        if not isinstance(self.rollback_started_at, Unset):
            rollback_started_at = self.rollback_started_at.isoformat()

        rollback_completed_at: str | Unset = UNSET
        if not isinstance(self.rollback_completed_at, Unset):
            rollback_completed_at = self.rollback_completed_at.isoformat()

        verification_status: str | Unset = UNSET
        if not isinstance(self.verification_status, Unset):
            verification_status = self.verification_status

        verification_error = self.verification_error

        verification_started_at: str | Unset = UNSET
        if not isinstance(self.verification_started_at, Unset):
            verification_started_at = self.verification_started_at.isoformat()

        verification_completed_at: str | Unset = UNSET
        if not isinstance(self.verification_completed_at, Unset):
            verification_completed_at = self.verification_completed_at.isoformat()

        release_graph: dict[str, Any] | Unset = UNSET
        if not isinstance(self.release_graph, Unset):
            release_graph = self.release_graph.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "promotion_id": promotion_id,
                "project_slug": project_slug,
                "from_environment": from_environment,
                "to_environment": to_environment,
                "promotion_hash": promotion_hash,
                "status": status,
                "created_at": created_at,
                "updated_at": updated_at,
                "workloads": workloads,
            }
        )
        if postgres_query_capture is not UNSET:
            field_dict["postgres_query_capture"] = postgres_query_capture
        if schema_receipt is not UNSET:
            field_dict["schema_receipt"] = schema_receipt
        if writer_receipt is not UNSET:
            field_dict["writer_receipt"] = writer_receipt
        if backup_receipt is not UNSET:
            field_dict["backup_receipt"] = backup_receipt
        if health is not UNSET:
            field_dict["health"] = health
        if sync_config is not UNSET:
            field_dict["sync_config"] = sync_config
        if error is not UNSET:
            field_dict["error"] = error
        if completed_at is not UNSET:
            field_dict["completed_at"] = completed_at
        if rollback_status is not UNSET:
            field_dict["rollback_status"] = rollback_status
        if rollback_error is not UNSET:
            field_dict["rollback_error"] = rollback_error
        if rollback_started_at is not UNSET:
            field_dict["rollback_started_at"] = rollback_started_at
        if rollback_completed_at is not UNSET:
            field_dict["rollback_completed_at"] = rollback_completed_at
        if verification_status is not UNSET:
            field_dict["verification_status"] = verification_status
        if verification_error is not UNSET:
            field_dict["verification_error"] = verification_error
        if verification_started_at is not UNSET:
            field_dict["verification_started_at"] = verification_started_at
        if verification_completed_at is not UNSET:
            field_dict["verification_completed_at"] = verification_completed_at
        if release_graph is not UNSET:
            field_dict["release_graph"] = release_graph

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.postgres_promotion_query_capture import (
            PostgresPromotionQueryCapture,
        )
        from ..models.project_environment_promotion_release_graph_response import (
            ProjectEnvironmentPromotionReleaseGraphResponse,
        )
        from ..models.project_environment_promotion_status_workload_response import (
            ProjectEnvironmentPromotionStatusWorkloadResponse,
        )
        from ..models.project_promotion_backup_receipt import (
            ProjectPromotionBackupReceipt,
        )
        from ..models.project_promotion_health import ProjectPromotionHealth
        from ..models.project_promotion_postgres_schema_receipt import (
            ProjectPromotionPostgresSchemaReceipt,
        )
        from ..models.project_promotion_postgres_writer_receipt import (
            ProjectPromotionPostgresWriterReceipt,
        )

        d = dict(src_dict)
        promotion_id = d.pop("promotion_id")

        project_slug = d.pop("project_slug")

        from_environment = d.pop("from_environment")

        to_environment = d.pop("to_environment")

        promotion_hash = d.pop("promotion_hash")

        status = check_project_environment_promotion_status_response_status(d.pop("status"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        workloads = []
        _workloads = d.pop("workloads")
        for workloads_item_data in _workloads:
            workloads_item = ProjectEnvironmentPromotionStatusWorkloadResponse.from_dict(workloads_item_data)

            workloads.append(workloads_item)

        _postgres_query_capture = d.pop("postgres_query_capture", UNSET)
        postgres_query_capture: PostgresPromotionQueryCapture | Unset
        if isinstance(_postgres_query_capture, Unset):
            postgres_query_capture = UNSET
        else:
            postgres_query_capture = PostgresPromotionQueryCapture.from_dict(_postgres_query_capture)

        _schema_receipt = d.pop("schema_receipt", UNSET)
        schema_receipt: ProjectPromotionPostgresSchemaReceipt | Unset
        if isinstance(_schema_receipt, Unset):
            schema_receipt = UNSET
        else:
            schema_receipt = ProjectPromotionPostgresSchemaReceipt.from_dict(_schema_receipt)

        _writer_receipt = d.pop("writer_receipt", UNSET)
        writer_receipt: ProjectPromotionPostgresWriterReceipt | Unset
        if isinstance(_writer_receipt, Unset):
            writer_receipt = UNSET
        else:
            writer_receipt = ProjectPromotionPostgresWriterReceipt.from_dict(_writer_receipt)

        _backup_receipt = d.pop("backup_receipt", UNSET)
        backup_receipt: ProjectPromotionBackupReceipt | Unset
        if isinstance(_backup_receipt, Unset):
            backup_receipt = UNSET
        else:
            backup_receipt = ProjectPromotionBackupReceipt.from_dict(_backup_receipt)

        _health = d.pop("health", UNSET)
        health: ProjectPromotionHealth | Unset
        if isinstance(_health, Unset):
            health = UNSET
        else:
            health = ProjectPromotionHealth.from_dict(_health)

        sync_config = d.pop("sync_config", UNSET)

        error = d.pop("error", UNSET)

        _completed_at = d.pop("completed_at", UNSET)
        completed_at: datetime.datetime | Unset
        if isinstance(_completed_at, Unset):
            completed_at = UNSET
        else:
            completed_at = datetime.datetime.fromisoformat(_completed_at)

        _rollback_status = d.pop("rollback_status", UNSET)
        rollback_status: ProjectEnvironmentPromotionStatusResponseRollbackStatus | Unset
        if isinstance(_rollback_status, Unset):
            rollback_status = UNSET
        else:
            rollback_status = check_project_environment_promotion_status_response_rollback_status(_rollback_status)

        rollback_error = d.pop("rollback_error", UNSET)

        _rollback_started_at = d.pop("rollback_started_at", UNSET)
        rollback_started_at: datetime.datetime | Unset
        if isinstance(_rollback_started_at, Unset):
            rollback_started_at = UNSET
        else:
            rollback_started_at = datetime.datetime.fromisoformat(_rollback_started_at)

        _rollback_completed_at = d.pop("rollback_completed_at", UNSET)
        rollback_completed_at: datetime.datetime | Unset
        if isinstance(_rollback_completed_at, Unset):
            rollback_completed_at = UNSET
        else:
            rollback_completed_at = datetime.datetime.fromisoformat(_rollback_completed_at)

        _verification_status = d.pop("verification_status", UNSET)
        verification_status: ProjectEnvironmentPromotionStatusResponseVerificationStatus | Unset
        if isinstance(_verification_status, Unset):
            verification_status = UNSET
        else:
            verification_status = check_project_environment_promotion_status_response_verification_status(
                _verification_status
            )

        verification_error = d.pop("verification_error", UNSET)

        _verification_started_at = d.pop("verification_started_at", UNSET)
        verification_started_at: datetime.datetime | Unset
        if isinstance(_verification_started_at, Unset):
            verification_started_at = UNSET
        else:
            verification_started_at = datetime.datetime.fromisoformat(_verification_started_at)

        _verification_completed_at = d.pop("verification_completed_at", UNSET)
        verification_completed_at: datetime.datetime | Unset
        if isinstance(_verification_completed_at, Unset):
            verification_completed_at = UNSET
        else:
            verification_completed_at = datetime.datetime.fromisoformat(_verification_completed_at)

        _release_graph = d.pop("release_graph", UNSET)
        release_graph: ProjectEnvironmentPromotionReleaseGraphResponse | Unset
        if isinstance(_release_graph, Unset):
            release_graph = UNSET
        else:
            release_graph = ProjectEnvironmentPromotionReleaseGraphResponse.from_dict(_release_graph)

        project_environment_promotion_status_response = cls(
            promotion_id=promotion_id,
            project_slug=project_slug,
            from_environment=from_environment,
            to_environment=to_environment,
            promotion_hash=promotion_hash,
            status=status,
            created_at=created_at,
            updated_at=updated_at,
            workloads=workloads,
            postgres_query_capture=postgres_query_capture,
            schema_receipt=schema_receipt,
            writer_receipt=writer_receipt,
            backup_receipt=backup_receipt,
            health=health,
            sync_config=sync_config,
            error=error,
            completed_at=completed_at,
            rollback_status=rollback_status,
            rollback_error=rollback_error,
            rollback_started_at=rollback_started_at,
            rollback_completed_at=rollback_completed_at,
            verification_status=verification_status,
            verification_error=verification_error,
            verification_started_at=verification_started_at,
            verification_completed_at=verification_completed_at,
            release_graph=release_graph,
        )

        project_environment_promotion_status_response.additional_properties = d
        return project_environment_promotion_status_response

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
