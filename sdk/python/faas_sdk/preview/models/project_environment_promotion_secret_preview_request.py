from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.project_environment_promotion_secret_preview_request_secrets import (
        ProjectEnvironmentPromotionSecretPreviewRequestSecrets,
    )
    from ..models.project_promotion_postgres_schema_manifest import (
        ProjectPromotionPostgresSchemaManifest,
    )
    from ..models.project_promotion_postgres_writer_evidence import (
        ProjectPromotionPostgresWriterEvidence,
    )


T = TypeVar("T", bound="ProjectEnvironmentPromotionSecretPreviewRequest")


@_attrs_define
class ProjectEnvironmentPromotionSecretPreviewRequest:
    """Environment promotion preview inputs referencing staged immutable secrets without plaintext values."""

    from_environment: str
    sync_config: bool
    verify: bool
    secrets: ProjectEnvironmentPromotionSecretPreviewRequestSecrets
    """ Complete destination secret key/version maps by workload. Values must be staged immutable UUIDs, never
    plaintext. """
    postgres_schema_baselines: ProjectPromotionPostgresSchemaManifest | Unset = UNSET
    """Reviewed SHA-256 digests for the complete destination managed PostgreSQL inventory."""
    postgres_writer_evidence: ProjectPromotionPostgresWriterEvidence | Unset = UNSET
    """Selects one migration and the exact retained pull request commit pair."""

    def to_dict(self) -> dict[str, Any]:
        from_environment = self.from_environment

        sync_config = self.sync_config

        verify = self.verify

        secrets = self.secrets.to_dict()

        postgres_schema_baselines: dict[str, Any] | Unset = UNSET
        if not isinstance(self.postgres_schema_baselines, Unset):
            postgres_schema_baselines = self.postgres_schema_baselines.to_dict()

        postgres_writer_evidence: dict[str, Any] | Unset = UNSET
        if not isinstance(self.postgres_writer_evidence, Unset):
            postgres_writer_evidence = self.postgres_writer_evidence.to_dict()

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "from_environment": from_environment,
                "sync_config": sync_config,
                "verify": verify,
                "secrets": secrets,
            }
        )
        if postgres_schema_baselines is not UNSET:
            field_dict["postgres_schema_baselines"] = postgres_schema_baselines
        if postgres_writer_evidence is not UNSET:
            field_dict["postgres_writer_evidence"] = postgres_writer_evidence

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.project_environment_promotion_secret_preview_request_secrets import (
            ProjectEnvironmentPromotionSecretPreviewRequestSecrets,
        )
        from ..models.project_promotion_postgres_schema_manifest import (
            ProjectPromotionPostgresSchemaManifest,
        )
        from ..models.project_promotion_postgres_writer_evidence import (
            ProjectPromotionPostgresWriterEvidence,
        )

        d = dict(src_dict)
        from_environment = d.pop("from_environment")

        sync_config = d.pop("sync_config")

        verify = d.pop("verify")

        secrets = ProjectEnvironmentPromotionSecretPreviewRequestSecrets.from_dict(d.pop("secrets"))

        _postgres_schema_baselines = d.pop("postgres_schema_baselines", UNSET)
        postgres_schema_baselines: ProjectPromotionPostgresSchemaManifest | Unset
        if isinstance(_postgres_schema_baselines, Unset):
            postgres_schema_baselines = UNSET
        else:
            postgres_schema_baselines = ProjectPromotionPostgresSchemaManifest.from_dict(_postgres_schema_baselines)

        _postgres_writer_evidence = d.pop("postgres_writer_evidence", UNSET)
        postgres_writer_evidence: ProjectPromotionPostgresWriterEvidence | Unset
        if isinstance(_postgres_writer_evidence, Unset):
            postgres_writer_evidence = UNSET
        else:
            postgres_writer_evidence = ProjectPromotionPostgresWriterEvidence.from_dict(_postgres_writer_evidence)

        project_environment_promotion_secret_preview_request = cls(
            from_environment=from_environment,
            sync_config=sync_config,
            verify=verify,
            secrets=secrets,
            postgres_schema_baselines=postgres_schema_baselines,
            postgres_writer_evidence=postgres_writer_evidence,
        )

        return project_environment_promotion_secret_preview_request
