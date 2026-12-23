from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.scoped_app_secret_response_delivery_status import (
    ScopedAppSecretResponseDeliveryStatus,
    check_scoped_app_secret_response_delivery_status,
)
from ..models.scoped_app_secret_response_last_delivery_error_code import (
    ScopedAppSecretResponseLastDeliveryErrorCode,
    check_scoped_app_secret_response_last_delivery_error_code,
)
from ..models.scoped_app_secret_response_last_runtime_reload_error_code import (
    ScopedAppSecretResponseLastRuntimeReloadErrorCode,
    check_scoped_app_secret_response_last_runtime_reload_error_code,
)
from ..models.scoped_app_secret_response_last_runtime_reload_projection import (
    ScopedAppSecretResponseLastRuntimeReloadProjection,
    check_scoped_app_secret_response_last_runtime_reload_projection,
)
from ..models.scoped_app_secret_response_last_runtime_reload_signal import (
    ScopedAppSecretResponseLastRuntimeReloadSignal,
    check_scoped_app_secret_response_last_runtime_reload_signal,
)
from ..models.scoped_app_secret_response_secret_class import (
    ScopedAppSecretResponseSecretClass,
    check_scoped_app_secret_response_secret_class,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.secret_runtime_reload_observation import SecretRuntimeReloadObservation


T = TypeVar("T", bound="ScopedAppSecretResponse")


@_attrs_define
class ScopedAppSecretResponse:
    """Per-row shape for the nested `secrets_by_scope` response
    (the env_by_scope).
    Same posture as AppSecretResponse but with an explicit
    `scope` field that carries the scope name on the wire
    so a CLI / dashboard can render "scope: staging" without
    a second lookup. Value is NEVER echoed (same posture as
    AppSecretResponse).

    """

    scope: str
    key: str
    secret_class: ScopedAppSecretResponseSecretClass
    """Class applied to the named secret in this scope; ephemeral disables init and warm captures, build keeps it
    out of the running app."""
    created_at: datetime.datetime
    updated_at: datetime.datetime
    delivery_version: int
    """Opaque monotonic version of the runtime value."""
    delivery_status: ScopedAppSecretResponseDeliveryStatus
    value_changed_at: datetime.datetime | Unset = UNSET
    synced_by: str | Unset = UNSET
    """Source of the provider sync that owns this key in this scope, such as doppler:shop/prd. Absent for a key set
    by hand."""
    kid: str | Unset = UNSET
    """age-1.. recipient string of the host identity that sealed this row. Empty for rows sealed before migration
    00166. Mirrors the `kid` field on the parent `AppSecretResponse` — see that schema for the cross-reference."""
    value_hash: str | Unset = UNSET
    """16-hex HMAC-SHA256(plaintext) keyed by the per-host host.hmac.key. Empty for older rows."""
    delivered_version: int | Unset = UNSET
    """Newest version confirmed in a successfully started runtime."""
    last_delivery_attempt_at: datetime.datetime | Unset = UNSET
    last_delivered_at: datetime.datetime | Unset = UNSET
    last_delivery_error_code: ScopedAppSecretResponseLastDeliveryErrorCode | Unset = UNSET
    last_delivered_wake_id: str | Unset = UNSET
    last_delivered_instance_id: str | Unset = UNSET
    last_runtime_reload_version: int | Unset = UNSET
    """Secret version associated with the latest guest-init projection/signal observation; compare with
    delivery_version to detect stale status. Not an application acknowledgement."""
    last_runtime_reload_projection: ScopedAppSecretResponseLastRuntimeReloadProjection | Unset = UNSET
    last_runtime_reload_signal: ScopedAppSecretResponseLastRuntimeReloadSignal | Unset = UNSET
    """Guest-init sent/queued signal outcome; does not mean the application applied the new credentials."""
    last_runtime_reload_at: datetime.datetime | Unset = UNSET
    last_runtime_reload_error_code: ScopedAppSecretResponseLastRuntimeReloadErrorCode | Unset = UNSET
    last_runtime_reload_instance_id: str | Unset = UNSET
    runtime_reload_observations: list[SecretRuntimeReloadObservation] | Unset = UNSET
    """For this scope, includes every active runtime authorized for the secret by its deployment, even before the
    runtime reports."""
    runtime_reload_targets_complete: bool | Unset = UNSET
    """Indicates whether this scoped row contains a complete authorized target set. Older control planes omit the
    marker, so acknowledgement waiters must fail closed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        scope = self.scope

        key = self.key

        secret_class: str = self.secret_class

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        delivery_version = self.delivery_version

        delivery_status: str = self.delivery_status

        value_changed_at: str | Unset = UNSET
        if not isinstance(self.value_changed_at, Unset):
            value_changed_at = self.value_changed_at.isoformat()

        synced_by = self.synced_by

        kid = self.kid

        value_hash = self.value_hash

        delivered_version = self.delivered_version

        last_delivery_attempt_at: str | Unset = UNSET
        if not isinstance(self.last_delivery_attempt_at, Unset):
            last_delivery_attempt_at = self.last_delivery_attempt_at.isoformat()

        last_delivered_at: str | Unset = UNSET
        if not isinstance(self.last_delivered_at, Unset):
            last_delivered_at = self.last_delivered_at.isoformat()

        last_delivery_error_code: str | Unset = UNSET
        if not isinstance(self.last_delivery_error_code, Unset):
            last_delivery_error_code = self.last_delivery_error_code

        last_delivered_wake_id = self.last_delivered_wake_id

        last_delivered_instance_id = self.last_delivered_instance_id

        last_runtime_reload_version = self.last_runtime_reload_version

        last_runtime_reload_projection: str | Unset = UNSET
        if not isinstance(self.last_runtime_reload_projection, Unset):
            last_runtime_reload_projection = self.last_runtime_reload_projection

        last_runtime_reload_signal: str | Unset = UNSET
        if not isinstance(self.last_runtime_reload_signal, Unset):
            last_runtime_reload_signal = self.last_runtime_reload_signal

        last_runtime_reload_at: str | Unset = UNSET
        if not isinstance(self.last_runtime_reload_at, Unset):
            last_runtime_reload_at = self.last_runtime_reload_at.isoformat()

        last_runtime_reload_error_code: str | Unset = UNSET
        if not isinstance(self.last_runtime_reload_error_code, Unset):
            last_runtime_reload_error_code = self.last_runtime_reload_error_code

        last_runtime_reload_instance_id = self.last_runtime_reload_instance_id

        runtime_reload_observations: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.runtime_reload_observations, Unset):
            runtime_reload_observations = []
            for runtime_reload_observations_item_data in self.runtime_reload_observations:
                runtime_reload_observations_item = runtime_reload_observations_item_data.to_dict()
                runtime_reload_observations.append(runtime_reload_observations_item)

        runtime_reload_targets_complete = self.runtime_reload_targets_complete

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "scope": scope,
                "key": key,
                "secret_class": secret_class,
                "created_at": created_at,
                "updated_at": updated_at,
                "delivery_version": delivery_version,
                "delivery_status": delivery_status,
            }
        )
        if value_changed_at is not UNSET:
            field_dict["value_changed_at"] = value_changed_at
        if synced_by is not UNSET:
            field_dict["synced_by"] = synced_by
        if kid is not UNSET:
            field_dict["kid"] = kid
        if value_hash is not UNSET:
            field_dict["value_hash"] = value_hash
        if delivered_version is not UNSET:
            field_dict["delivered_version"] = delivered_version
        if last_delivery_attempt_at is not UNSET:
            field_dict["last_delivery_attempt_at"] = last_delivery_attempt_at
        if last_delivered_at is not UNSET:
            field_dict["last_delivered_at"] = last_delivered_at
        if last_delivery_error_code is not UNSET:
            field_dict["last_delivery_error_code"] = last_delivery_error_code
        if last_delivered_wake_id is not UNSET:
            field_dict["last_delivered_wake_id"] = last_delivered_wake_id
        if last_delivered_instance_id is not UNSET:
            field_dict["last_delivered_instance_id"] = last_delivered_instance_id
        if last_runtime_reload_version is not UNSET:
            field_dict["last_runtime_reload_version"] = last_runtime_reload_version
        if last_runtime_reload_projection is not UNSET:
            field_dict["last_runtime_reload_projection"] = last_runtime_reload_projection
        if last_runtime_reload_signal is not UNSET:
            field_dict["last_runtime_reload_signal"] = last_runtime_reload_signal
        if last_runtime_reload_at is not UNSET:
            field_dict["last_runtime_reload_at"] = last_runtime_reload_at
        if last_runtime_reload_error_code is not UNSET:
            field_dict["last_runtime_reload_error_code"] = last_runtime_reload_error_code
        if last_runtime_reload_instance_id is not UNSET:
            field_dict["last_runtime_reload_instance_id"] = last_runtime_reload_instance_id
        if runtime_reload_observations is not UNSET:
            field_dict["runtime_reload_observations"] = runtime_reload_observations
        if runtime_reload_targets_complete is not UNSET:
            field_dict["runtime_reload_targets_complete"] = runtime_reload_targets_complete

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.secret_runtime_reload_observation import SecretRuntimeReloadObservation

        d = dict(src_dict)
        scope = d.pop("scope")

        key = d.pop("key")

        secret_class = check_scoped_app_secret_response_secret_class(d.pop("secret_class"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        delivery_version = d.pop("delivery_version")

        delivery_status = check_scoped_app_secret_response_delivery_status(d.pop("delivery_status"))

        _value_changed_at = d.pop("value_changed_at", UNSET)
        value_changed_at: datetime.datetime | Unset
        if isinstance(_value_changed_at, Unset):
            value_changed_at = UNSET
        else:
            value_changed_at = datetime.datetime.fromisoformat(_value_changed_at)

        synced_by = d.pop("synced_by", UNSET)

        kid = d.pop("kid", UNSET)

        value_hash = d.pop("value_hash", UNSET)

        delivered_version = d.pop("delivered_version", UNSET)

        _last_delivery_attempt_at = d.pop("last_delivery_attempt_at", UNSET)
        last_delivery_attempt_at: datetime.datetime | Unset
        if isinstance(_last_delivery_attempt_at, Unset):
            last_delivery_attempt_at = UNSET
        else:
            last_delivery_attempt_at = datetime.datetime.fromisoformat(_last_delivery_attempt_at)

        _last_delivered_at = d.pop("last_delivered_at", UNSET)
        last_delivered_at: datetime.datetime | Unset
        if isinstance(_last_delivered_at, Unset):
            last_delivered_at = UNSET
        else:
            last_delivered_at = datetime.datetime.fromisoformat(_last_delivered_at)

        _last_delivery_error_code = d.pop("last_delivery_error_code", UNSET)
        last_delivery_error_code: ScopedAppSecretResponseLastDeliveryErrorCode | Unset
        if isinstance(_last_delivery_error_code, Unset):
            last_delivery_error_code = UNSET
        else:
            last_delivery_error_code = check_scoped_app_secret_response_last_delivery_error_code(
                _last_delivery_error_code
            )

        last_delivered_wake_id = d.pop("last_delivered_wake_id", UNSET)

        last_delivered_instance_id = d.pop("last_delivered_instance_id", UNSET)

        last_runtime_reload_version = d.pop("last_runtime_reload_version", UNSET)

        _last_runtime_reload_projection = d.pop("last_runtime_reload_projection", UNSET)
        last_runtime_reload_projection: ScopedAppSecretResponseLastRuntimeReloadProjection | Unset
        if isinstance(_last_runtime_reload_projection, Unset):
            last_runtime_reload_projection = UNSET
        else:
            last_runtime_reload_projection = check_scoped_app_secret_response_last_runtime_reload_projection(
                _last_runtime_reload_projection
            )

        _last_runtime_reload_signal = d.pop("last_runtime_reload_signal", UNSET)
        last_runtime_reload_signal: ScopedAppSecretResponseLastRuntimeReloadSignal | Unset
        if isinstance(_last_runtime_reload_signal, Unset):
            last_runtime_reload_signal = UNSET
        else:
            last_runtime_reload_signal = check_scoped_app_secret_response_last_runtime_reload_signal(
                _last_runtime_reload_signal
            )

        _last_runtime_reload_at = d.pop("last_runtime_reload_at", UNSET)
        last_runtime_reload_at: datetime.datetime | Unset
        if isinstance(_last_runtime_reload_at, Unset):
            last_runtime_reload_at = UNSET
        else:
            last_runtime_reload_at = datetime.datetime.fromisoformat(_last_runtime_reload_at)

        _last_runtime_reload_error_code = d.pop("last_runtime_reload_error_code", UNSET)
        last_runtime_reload_error_code: ScopedAppSecretResponseLastRuntimeReloadErrorCode | Unset
        if isinstance(_last_runtime_reload_error_code, Unset):
            last_runtime_reload_error_code = UNSET
        else:
            last_runtime_reload_error_code = check_scoped_app_secret_response_last_runtime_reload_error_code(
                _last_runtime_reload_error_code
            )

        last_runtime_reload_instance_id = d.pop("last_runtime_reload_instance_id", UNSET)

        _runtime_reload_observations = d.pop("runtime_reload_observations", UNSET)
        runtime_reload_observations: list[SecretRuntimeReloadObservation] | Unset = UNSET
        if _runtime_reload_observations is not UNSET:
            runtime_reload_observations = []
            for runtime_reload_observations_item_data in _runtime_reload_observations:
                runtime_reload_observations_item = SecretRuntimeReloadObservation.from_dict(
                    runtime_reload_observations_item_data
                )

                runtime_reload_observations.append(runtime_reload_observations_item)

        runtime_reload_targets_complete = d.pop("runtime_reload_targets_complete", UNSET)

        scoped_app_secret_response = cls(
            scope=scope,
            key=key,
            secret_class=secret_class,
            created_at=created_at,
            updated_at=updated_at,
            delivery_version=delivery_version,
            delivery_status=delivery_status,
            value_changed_at=value_changed_at,
            synced_by=synced_by,
            kid=kid,
            value_hash=value_hash,
            delivered_version=delivered_version,
            last_delivery_attempt_at=last_delivery_attempt_at,
            last_delivered_at=last_delivered_at,
            last_delivery_error_code=last_delivery_error_code,
            last_delivered_wake_id=last_delivered_wake_id,
            last_delivered_instance_id=last_delivered_instance_id,
            last_runtime_reload_version=last_runtime_reload_version,
            last_runtime_reload_projection=last_runtime_reload_projection,
            last_runtime_reload_signal=last_runtime_reload_signal,
            last_runtime_reload_at=last_runtime_reload_at,
            last_runtime_reload_error_code=last_runtime_reload_error_code,
            last_runtime_reload_instance_id=last_runtime_reload_instance_id,
            runtime_reload_observations=runtime_reload_observations,
            runtime_reload_targets_complete=runtime_reload_targets_complete,
        )

        scoped_app_secret_response.additional_properties = d
        return scoped_app_secret_response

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
