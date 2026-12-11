from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.data_api_pool_evidence_code import DataAPIPoolEvidenceCode, check_data_api_pool_evidence_code
from ..models.data_api_pool_evidence_source import DataAPIPoolEvidenceSource, check_data_api_pool_evidence_source
from ..models.data_api_pool_evidence_status import DataAPIPoolEvidenceStatus, check_data_api_pool_evidence_status
from ..models.data_api_pool_evidence_version import DataAPIPoolEvidenceVersion, check_data_api_pool_evidence_version
from ..types import UNSET, Unset

T = TypeVar("T", bound="DataAPIPoolEvidence")


@_attrs_define
class DataAPIPoolEvidence:
    """Matching configured connection limits across the serving Data API replicas of one binding, including any reserved
    refresh reader.

    """

    version: DataAPIPoolEvidenceVersion
    app_id: UUID
    scope: str
    database_id: UUID
    binding_id: UUID
    status: DataAPIPoolEvidenceStatus
    code: DataAPIPoolEvidenceCode
    source: DataAPIPoolEvidenceSource
    project_id: UUID | Unset = UNSET
    environment_id: UUID | Unset = UNSET
    deployment_id: UUID | Unset = UNSET
    pool_max: int | Unset = UNSET
    observed_replicas: int | Unset = UNSET
    observed_at: datetime.datetime | Unset = UNSET
    expires_at: datetime.datetime | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        version: int = self.version

        app_id = str(self.app_id)

        scope = self.scope

        database_id = str(self.database_id)

        binding_id = str(self.binding_id)

        status: str = self.status

        code: str = self.code

        source: str = self.source

        project_id: str | Unset = UNSET
        if not isinstance(self.project_id, Unset):
            project_id = str(self.project_id)

        environment_id: str | Unset = UNSET
        if not isinstance(self.environment_id, Unset):
            environment_id = str(self.environment_id)

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        pool_max = self.pool_max

        observed_replicas = self.observed_replicas

        observed_at: str | Unset = UNSET
        if not isinstance(self.observed_at, Unset):
            observed_at = self.observed_at.isoformat()

        expires_at: str | Unset = UNSET
        if not isinstance(self.expires_at, Unset):
            expires_at = self.expires_at.isoformat()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "version": version,
                "app_id": app_id,
                "scope": scope,
                "database_id": database_id,
                "binding_id": binding_id,
                "status": status,
                "code": code,
                "source": source,
            }
        )
        if project_id is not UNSET:
            field_dict["project_id"] = project_id
        if environment_id is not UNSET:
            field_dict["environment_id"] = environment_id
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if pool_max is not UNSET:
            field_dict["pool_max"] = pool_max
        if observed_replicas is not UNSET:
            field_dict["observed_replicas"] = observed_replicas
        if observed_at is not UNSET:
            field_dict["observed_at"] = observed_at
        if expires_at is not UNSET:
            field_dict["expires_at"] = expires_at

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        version = check_data_api_pool_evidence_version(d.pop("version"))

        app_id = UUID(d.pop("app_id"))

        scope = d.pop("scope")

        database_id = UUID(d.pop("database_id"))

        binding_id = UUID(d.pop("binding_id"))

        status = check_data_api_pool_evidence_status(d.pop("status"))

        code = check_data_api_pool_evidence_code(d.pop("code"))

        source = check_data_api_pool_evidence_source(d.pop("source"))

        _project_id = d.pop("project_id", UNSET)
        project_id: UUID | Unset
        if isinstance(_project_id, Unset):
            project_id = UNSET
        else:
            project_id = UUID(_project_id)

        _environment_id = d.pop("environment_id", UNSET)
        environment_id: UUID | Unset
        if isinstance(_environment_id, Unset):
            environment_id = UNSET
        else:
            environment_id = UUID(_environment_id)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        pool_max = d.pop("pool_max", UNSET)

        observed_replicas = d.pop("observed_replicas", UNSET)

        _observed_at = d.pop("observed_at", UNSET)
        observed_at: datetime.datetime | Unset
        if isinstance(_observed_at, Unset):
            observed_at = UNSET
        else:
            observed_at = datetime.datetime.fromisoformat(_observed_at)

        _expires_at = d.pop("expires_at", UNSET)
        expires_at: datetime.datetime | Unset
        if isinstance(_expires_at, Unset):
            expires_at = UNSET
        else:
            expires_at = datetime.datetime.fromisoformat(_expires_at)

        data_api_pool_evidence = cls(
            version=version,
            app_id=app_id,
            scope=scope,
            database_id=database_id,
            binding_id=binding_id,
            status=status,
            code=code,
            source=source,
            project_id=project_id,
            environment_id=environment_id,
            deployment_id=deployment_id,
            pool_max=pool_max,
            observed_replicas=observed_replicas,
            observed_at=observed_at,
            expires_at=expires_at,
        )

        data_api_pool_evidence.additional_properties = d
        return data_api_pool_evidence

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
