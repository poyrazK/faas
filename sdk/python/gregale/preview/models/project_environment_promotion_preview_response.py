from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_config_diff_response import ProjectEnvironmentConfigDiffResponse
    from ..models.project_environment_promotion_change import ProjectEnvironmentPromotionChange
    from ..models.project_environment_qualification_response import ProjectEnvironmentQualificationResponse
    from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy
    from ..models.project_promotion_health_policy import ProjectPromotionHealthPolicy
    from ..models.project_promotion_postgres_recovery import ProjectPromotionPostgresRecovery
    from ..models.project_promotion_postgres_schema_gate import ProjectPromotionPostgresSchemaGate
    from ..models.project_promotion_postgres_writer_gate import ProjectPromotionPostgresWriterGate
    from ..models.project_promotion_postgres_writer_preflight import ProjectPromotionPostgresWriterPreflight
    from ..models.project_release_secret_configuration import ProjectReleaseSecretConfiguration
    from ..models.project_release_set_response import ProjectReleaseSetResponse


T = TypeVar("T", bound="ProjectEnvironmentPromotionPreviewResponse")


@_attrs_define
class ProjectEnvironmentPromotionPreviewResponse:
    """Read-only promotion preview between two registered project environments."""

    project_slug: str
    from_environment: str
    to_environment: str
    to_environment_protected: bool
    approval_required: bool
    can_promote: bool
    config_diff: ProjectEnvironmentConfigDiffResponse
    """Stable key-level diff between two project environment configuration snapshots."""
    changes: list[ProjectEnvironmentPromotionChange]
    release_graph_mode: bool
    """True when promotion stages deployments dark and atomically activates a project release graph."""
    promotion_hash: str
    promotion_token: str
    """Preview identity. Empty for a verdict-only writer preflight and when a requested PostgreSQL schema or
    detailed writer check blocks promotion."""
    promotion_backup_policy: ProjectPromotionBackupPolicy | Unset = UNSET
    """An environment's revisioned portable backup requirement for new promotion admissions."""
    postgres_recovery: ProjectPromotionPostgresRecovery | Unset = UNSET
    """Advisory recovery evidence for destination PostgreSQL bindings. The promotion identity and admission use
    their own checks."""
    postgres_schema: ProjectPromotionPostgresSchemaGate | Unset = UNSET
    """Verdict for the requested schema check, without catalog definitions."""
    postgres_writer: ProjectPromotionPostgresWriterGate | Unset = UNSET
    """Read-only writer compatibility verdict for the selected source and destination releases."""
    postgres_writer_preflight: ProjectPromotionPostgresWriterPreflight | Unset = UNSET
    """Staged writer compatibility verdict scoped to a current source qualification and the selected releases."""
    secrets: ProjectReleaseSecretConfiguration | Unset = UNSET
    """Candidate and baseline immutable secret version references bound to an atomic release."""
    destination_config_hash: str | Unset = UNSET
    """Hash of the configuration resolved with destination service bindings; included in the promotion identity."""
    health: ProjectPromotionHealthPolicy | Unset = UNSET
    """Destination probe and optional migration contract bound to the exact promotion preview and approval."""
    sync_config: bool | Unset = UNSET
    """Whether this exact promotion will copy the source's non-secret configuration to the target."""
    blocking_reasons: list[str] | Unset = UNSET
    skipped_release_commands: list[str] | Unset = UNSET
    """Changed workloads whose release command this promotion would not run in the target. Promoting then needs
    skip_release_command."""
    from_release_set: ProjectReleaseSetResponse | Unset = UNSET
    """Immutable project deployment graph. Active sets do not expire; when replaced, their TTL starts and
    expires_at is set."""
    to_release_set: ProjectReleaseSetResponse | Unset = UNSET
    """Immutable project deployment graph. Active sets do not expire; when replaced, their TTL starts and
    expires_at is set."""
    release_ttl_seconds: int | Unset = UNSET
    """Compatibility window used by the promoted release graph."""
    qualification_required: bool | Unset = UNSET
    """True when a protected-target promotion requires a fresh source qualification."""
    qualification: ProjectEnvironmentQualificationResponse | Unset = UNSET
    """Non-secret, 24-hour qualification receipt for an immutable release set and the exact source configuration
    and per-workload secret revision snapshots probed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        project_slug = self.project_slug

        from_environment = self.from_environment

        to_environment = self.to_environment

        to_environment_protected = self.to_environment_protected

        approval_required = self.approval_required

        can_promote = self.can_promote

        config_diff = self.config_diff.to_dict()

        changes = []
        for changes_item_data in self.changes:
            changes_item = changes_item_data.to_dict()
            changes.append(changes_item)

        release_graph_mode = self.release_graph_mode

        promotion_hash = self.promotion_hash

        promotion_token = self.promotion_token

        promotion_backup_policy: dict[str, Any] | Unset = UNSET
        if not isinstance(self.promotion_backup_policy, Unset):
            promotion_backup_policy = self.promotion_backup_policy.to_dict()

        postgres_recovery: dict[str, Any] | Unset = UNSET
        if not isinstance(self.postgres_recovery, Unset):
            postgres_recovery = self.postgres_recovery.to_dict()

        postgres_schema: dict[str, Any] | Unset = UNSET
        if not isinstance(self.postgres_schema, Unset):
            postgres_schema = self.postgres_schema.to_dict()

        postgres_writer: dict[str, Any] | Unset = UNSET
        if not isinstance(self.postgres_writer, Unset):
            postgres_writer = self.postgres_writer.to_dict()

        postgres_writer_preflight: dict[str, Any] | Unset = UNSET
        if not isinstance(self.postgres_writer_preflight, Unset):
            postgres_writer_preflight = self.postgres_writer_preflight.to_dict()

        secrets: dict[str, Any] | Unset = UNSET
        if not isinstance(self.secrets, Unset):
            secrets = self.secrets.to_dict()

        destination_config_hash = self.destination_config_hash

        health: dict[str, Any] | Unset = UNSET
        if not isinstance(self.health, Unset):
            health = self.health.to_dict()

        sync_config = self.sync_config

        blocking_reasons: list[str] | Unset = UNSET
        if not isinstance(self.blocking_reasons, Unset):
            blocking_reasons = self.blocking_reasons

        skipped_release_commands: list[str] | Unset = UNSET
        if not isinstance(self.skipped_release_commands, Unset):
            skipped_release_commands = self.skipped_release_commands

        from_release_set: dict[str, Any] | Unset = UNSET
        if not isinstance(self.from_release_set, Unset):
            from_release_set = self.from_release_set.to_dict()

        to_release_set: dict[str, Any] | Unset = UNSET
        if not isinstance(self.to_release_set, Unset):
            to_release_set = self.to_release_set.to_dict()

        release_ttl_seconds = self.release_ttl_seconds

        qualification_required = self.qualification_required

        qualification: dict[str, Any] | Unset = UNSET
        if not isinstance(self.qualification, Unset):
            qualification = self.qualification.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "project_slug": project_slug,
                "from_environment": from_environment,
                "to_environment": to_environment,
                "to_environment_protected": to_environment_protected,
                "approval_required": approval_required,
                "can_promote": can_promote,
                "config_diff": config_diff,
                "changes": changes,
                "release_graph_mode": release_graph_mode,
                "promotion_hash": promotion_hash,
                "promotion_token": promotion_token,
            }
        )
        if promotion_backup_policy is not UNSET:
            field_dict["promotion_backup_policy"] = promotion_backup_policy
        if postgres_recovery is not UNSET:
            field_dict["postgres_recovery"] = postgres_recovery
        if postgres_schema is not UNSET:
            field_dict["postgres_schema"] = postgres_schema
        if postgres_writer is not UNSET:
            field_dict["postgres_writer"] = postgres_writer
        if postgres_writer_preflight is not UNSET:
            field_dict["postgres_writer_preflight"] = postgres_writer_preflight
        if secrets is not UNSET:
            field_dict["secrets"] = secrets
        if destination_config_hash is not UNSET:
            field_dict["destination_config_hash"] = destination_config_hash
        if health is not UNSET:
            field_dict["health"] = health
        if sync_config is not UNSET:
            field_dict["sync_config"] = sync_config
        if blocking_reasons is not UNSET:
            field_dict["blocking_reasons"] = blocking_reasons
        if skipped_release_commands is not UNSET:
            field_dict["skipped_release_commands"] = skipped_release_commands
        if from_release_set is not UNSET:
            field_dict["from_release_set"] = from_release_set
        if to_release_set is not UNSET:
            field_dict["to_release_set"] = to_release_set
        if release_ttl_seconds is not UNSET:
            field_dict["release_ttl_seconds"] = release_ttl_seconds
        if qualification_required is not UNSET:
            field_dict["qualification_required"] = qualification_required
        if qualification is not UNSET:
            field_dict["qualification"] = qualification

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_config_diff_response import ProjectEnvironmentConfigDiffResponse
        from ..models.project_environment_promotion_change import ProjectEnvironmentPromotionChange
        from ..models.project_environment_qualification_response import ProjectEnvironmentQualificationResponse
        from ..models.project_promotion_backup_policy import ProjectPromotionBackupPolicy
        from ..models.project_promotion_health_policy import ProjectPromotionHealthPolicy
        from ..models.project_promotion_postgres_recovery import ProjectPromotionPostgresRecovery
        from ..models.project_promotion_postgres_schema_gate import ProjectPromotionPostgresSchemaGate
        from ..models.project_promotion_postgres_writer_gate import ProjectPromotionPostgresWriterGate
        from ..models.project_promotion_postgres_writer_preflight import ProjectPromotionPostgresWriterPreflight
        from ..models.project_release_secret_configuration import ProjectReleaseSecretConfiguration
        from ..models.project_release_set_response import ProjectReleaseSetResponse

        d = dict(src_dict)
        project_slug = d.pop("project_slug")

        from_environment = d.pop("from_environment")

        to_environment = d.pop("to_environment")

        to_environment_protected = d.pop("to_environment_protected")

        approval_required = d.pop("approval_required")

        can_promote = d.pop("can_promote")

        config_diff = ProjectEnvironmentConfigDiffResponse.from_dict(d.pop("config_diff"))

        changes = []
        _changes = d.pop("changes")
        for changes_item_data in _changes:
            changes_item = ProjectEnvironmentPromotionChange.from_dict(changes_item_data)

            changes.append(changes_item)

        release_graph_mode = d.pop("release_graph_mode")

        promotion_hash = d.pop("promotion_hash")

        promotion_token = d.pop("promotion_token")

        _promotion_backup_policy = d.pop("promotion_backup_policy", UNSET)
        promotion_backup_policy: ProjectPromotionBackupPolicy | Unset
        if isinstance(_promotion_backup_policy, Unset):
            promotion_backup_policy = UNSET
        else:
            promotion_backup_policy = ProjectPromotionBackupPolicy.from_dict(_promotion_backup_policy)

        _postgres_recovery = d.pop("postgres_recovery", UNSET)
        postgres_recovery: ProjectPromotionPostgresRecovery | Unset
        if isinstance(_postgres_recovery, Unset):
            postgres_recovery = UNSET
        else:
            postgres_recovery = ProjectPromotionPostgresRecovery.from_dict(_postgres_recovery)

        _postgres_schema = d.pop("postgres_schema", UNSET)
        postgres_schema: ProjectPromotionPostgresSchemaGate | Unset
        if isinstance(_postgres_schema, Unset):
            postgres_schema = UNSET
        else:
            postgres_schema = ProjectPromotionPostgresSchemaGate.from_dict(_postgres_schema)

        _postgres_writer = d.pop("postgres_writer", UNSET)
        postgres_writer: ProjectPromotionPostgresWriterGate | Unset
        if isinstance(_postgres_writer, Unset):
            postgres_writer = UNSET
        else:
            postgres_writer = ProjectPromotionPostgresWriterGate.from_dict(_postgres_writer)

        _postgres_writer_preflight = d.pop("postgres_writer_preflight", UNSET)
        postgres_writer_preflight: ProjectPromotionPostgresWriterPreflight | Unset
        if isinstance(_postgres_writer_preflight, Unset):
            postgres_writer_preflight = UNSET
        else:
            postgres_writer_preflight = ProjectPromotionPostgresWriterPreflight.from_dict(_postgres_writer_preflight)

        _secrets = d.pop("secrets", UNSET)
        secrets: ProjectReleaseSecretConfiguration | Unset
        if isinstance(_secrets, Unset):
            secrets = UNSET
        else:
            secrets = ProjectReleaseSecretConfiguration.from_dict(_secrets)

        destination_config_hash = d.pop("destination_config_hash", UNSET)

        _health = d.pop("health", UNSET)
        health: ProjectPromotionHealthPolicy | Unset
        if isinstance(_health, Unset):
            health = UNSET
        else:
            health = ProjectPromotionHealthPolicy.from_dict(_health)

        sync_config = d.pop("sync_config", UNSET)

        blocking_reasons = cast(list[str], d.pop("blocking_reasons", UNSET))

        skipped_release_commands = cast(list[str], d.pop("skipped_release_commands", UNSET))

        _from_release_set = d.pop("from_release_set", UNSET)
        from_release_set: ProjectReleaseSetResponse | Unset
        if isinstance(_from_release_set, Unset):
            from_release_set = UNSET
        else:
            from_release_set = ProjectReleaseSetResponse.from_dict(_from_release_set)

        _to_release_set = d.pop("to_release_set", UNSET)
        to_release_set: ProjectReleaseSetResponse | Unset
        if isinstance(_to_release_set, Unset):
            to_release_set = UNSET
        else:
            to_release_set = ProjectReleaseSetResponse.from_dict(_to_release_set)

        release_ttl_seconds = d.pop("release_ttl_seconds", UNSET)

        qualification_required = d.pop("qualification_required", UNSET)

        _qualification = d.pop("qualification", UNSET)
        qualification: ProjectEnvironmentQualificationResponse | Unset
        if isinstance(_qualification, Unset):
            qualification = UNSET
        else:
            qualification = ProjectEnvironmentQualificationResponse.from_dict(_qualification)

        project_environment_promotion_preview_response = cls(
            project_slug=project_slug,
            from_environment=from_environment,
            to_environment=to_environment,
            to_environment_protected=to_environment_protected,
            approval_required=approval_required,
            can_promote=can_promote,
            config_diff=config_diff,
            changes=changes,
            release_graph_mode=release_graph_mode,
            promotion_hash=promotion_hash,
            promotion_token=promotion_token,
            promotion_backup_policy=promotion_backup_policy,
            postgres_recovery=postgres_recovery,
            postgres_schema=postgres_schema,
            postgres_writer=postgres_writer,
            postgres_writer_preflight=postgres_writer_preflight,
            secrets=secrets,
            destination_config_hash=destination_config_hash,
            health=health,
            sync_config=sync_config,
            blocking_reasons=blocking_reasons,
            skipped_release_commands=skipped_release_commands,
            from_release_set=from_release_set,
            to_release_set=to_release_set,
            release_ttl_seconds=release_ttl_seconds,
            qualification_required=qualification_required,
            qualification=qualification,
        )

        project_environment_promotion_preview_response.additional_properties = d
        return project_environment_promotion_preview_response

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
