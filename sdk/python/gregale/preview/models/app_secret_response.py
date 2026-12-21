from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.app_secret_response_delivery_status import (
    AppSecretResponseDeliveryStatus,
    check_app_secret_response_delivery_status,
)
from ..models.app_secret_response_last_delivery_error_code import (
    AppSecretResponseLastDeliveryErrorCode,
    check_app_secret_response_last_delivery_error_code,
)
from ..models.app_secret_response_last_runtime_reload_error_code import (
    AppSecretResponseLastRuntimeReloadErrorCode,
    check_app_secret_response_last_runtime_reload_error_code,
)
from ..models.app_secret_response_last_runtime_reload_projection import (
    AppSecretResponseLastRuntimeReloadProjection,
    check_app_secret_response_last_runtime_reload_projection,
)
from ..models.app_secret_response_last_runtime_reload_signal import (
    AppSecretResponseLastRuntimeReloadSignal,
    check_app_secret_response_last_runtime_reload_signal,
)
from ..models.app_secret_response_secret_class import (
    AppSecretResponseSecretClass,
    check_app_secret_response_secret_class,
)
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.config_change_receipt import ConfigChangeReceipt
    from ..models.secret_runtime_reload_observation import SecretRuntimeReloadObservation


T = TypeVar("T", bound="AppSecretResponse")


@_attrs_define
class AppSecretResponse:
    """A sealed secret envelope: key name, sealed ciphertext (server can't read it), version, and timestamps. Scope is the
    env-scope the row belongs to. Older clients see scope='default' echoed on every row.

    """

    key: str
    scope: str
    secret_class: AppSecretResponseSecretClass
    """Storage policy for this row: ephemeral values prevent future VM snapshots in the row's scope; build values
    reach builds only."""
    created_at: datetime.datetime
    updated_at: datetime.datetime
    delivery_version: int
    """Opaque monotonic version of the runtime value. Advances on value mutation, not host-key reseal."""
    delivery_status: AppSecretResponseDeliveryStatus
    """Delivery state for the current delivery_version. A concurrent rotation remains pending until that exact
    version starts successfully."""
    value_changed_at: datetime.datetime | Unset = UNSET
    config_change: ConfigChangeReceipt | Unset = UNSET
    """The config revision an env or secret write recorded and the guard watching it."""
    kid: str | Unset = UNSET
    """age-1.. recipient string of the host identity that sealed this row. Empty for rows sealed before migration
    00166."""
    value_hash: str | Unset = UNSET
    """16-hex HMAC-SHA256(plaintext) keyed by the per-host host.hmac.key. Empty for older rows. Same value across
    scopes = byte-identical plaintext."""
    delivered_version: int | Unset = UNSET
    """Newest version confirmed in a successfully started runtime. Omitted until the first successful delivery."""
    last_delivery_attempt_at: datetime.datetime | Unset = UNSET
    last_delivered_at: datetime.datetime | Unset = UNSET
    last_delivery_error_code: AppSecretResponseLastDeliveryErrorCode | Unset = UNSET
    """Non-sensitive closed failure reason for the current version; omitted unless delivery_status is failed."""
    last_delivered_wake_id: str | Unset = UNSET
    """Wake correlation id of the most recent successful delivery."""
    last_delivered_instance_id: str | Unset = UNSET
    """Runtime instance that most recently received a secret version."""
    last_runtime_reload_version: int | Unset = UNSET
    """Secret version associated with the latest guest-init projection/signal observation. Compare with
    delivery_version; a mismatch means the observation is stale. This is not application acknowledgement."""
    last_runtime_reload_projection: AppSecretResponseLastRuntimeReloadProjection | Unset = UNSET
    """Whether guest-init updated the local projection, found it already current, or failed to write it."""
    last_runtime_reload_signal: AppSecretResponseLastRuntimeReloadSignal | Unset = UNSET
    """Whether guest-init sent or queued its configured signal. This does not mean the application applied the new
    credentials."""
    last_runtime_reload_at: datetime.datetime | Unset = UNSET
    last_runtime_reload_error_code: AppSecretResponseLastRuntimeReloadErrorCode | Unset = UNSET
    """Closed, non-sensitive guest-init outcome code."""
    last_runtime_reload_instance_id: str | Unset = UNSET
    """Runtime instance that reported this projection/signal outcome."""
    runtime_reload_observations: list[SecretRuntimeReloadObservation] | Unset = UNSET
    """Complete current roster of active runtimes authorized for this secret by the deployment scope and
    env_secrets allowlist. Missing guest reports are represented explicitly."""
    runtime_reload_targets_complete: bool | Unset = UNSET
    """True when this response includes the complete active, secret-authorized runtime roster. The field is absent
    from older control-plane responses; callers must fail closed when waiting for acknowledgements."""
    synced_by: str | Unset = UNSET
    """Source of the provider sync that owns this key, such as doppler:shop/prd. Absent for a key set by hand; a
    synced key can only be changed in the provider or after it is detached."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        key = self.key

        scope = self.scope

        secret_class: str = self.secret_class

        created_at = self.created_at.isoformat()

        updated_at = self.updated_at.isoformat()

        delivery_version = self.delivery_version

        delivery_status: str = self.delivery_status

        value_changed_at: str | Unset = UNSET
        if not isinstance(self.value_changed_at, Unset):
            value_changed_at = self.value_changed_at.isoformat()

        config_change: dict[str, Any] | Unset = UNSET
        if not isinstance(self.config_change, Unset):
            config_change = self.config_change.to_dict()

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

        synced_by = self.synced_by

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "key": key,
                "scope": scope,
                "secret_class": secret_class,
                "created_at": created_at,
                "updated_at": updated_at,
                "delivery_version": delivery_version,
                "delivery_status": delivery_status,
            }
        )
        if value_changed_at is not UNSET:
            field_dict["value_changed_at"] = value_changed_at
        if config_change is not UNSET:
            field_dict["config_change"] = config_change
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
        if synced_by is not UNSET:
            field_dict["synced_by"] = synced_by

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.config_change_receipt import ConfigChangeReceipt
        from ..models.secret_runtime_reload_observation import SecretRuntimeReloadObservation

        d = dict(src_dict)
        key = d.pop("key")

        scope = d.pop("scope")

        secret_class = check_app_secret_response_secret_class(d.pop("secret_class"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        updated_at = datetime.datetime.fromisoformat(d.pop("updated_at"))

        delivery_version = d.pop("delivery_version")

        delivery_status = check_app_secret_response_delivery_status(d.pop("delivery_status"))

        _value_changed_at = d.pop("value_changed_at", UNSET)
        value_changed_at: datetime.datetime | Unset
        if isinstance(_value_changed_at, Unset):
            value_changed_at = UNSET
        else:
            value_changed_at = datetime.datetime.fromisoformat(_value_changed_at)

        _config_change = d.pop("config_change", UNSET)
        config_change: ConfigChangeReceipt | Unset
        if isinstance(_config_change, Unset):
            config_change = UNSET
        else:
            config_change = ConfigChangeReceipt.from_dict(_config_change)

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
        last_delivery_error_code: AppSecretResponseLastDeliveryErrorCode | Unset
        if isinstance(_last_delivery_error_code, Unset):
            last_delivery_error_code = UNSET
        else:
            last_delivery_error_code = check_app_secret_response_last_delivery_error_code(_last_delivery_error_code)

        last_delivered_wake_id = d.pop("last_delivered_wake_id", UNSET)

        last_delivered_instance_id = d.pop("last_delivered_instance_id", UNSET)

        last_runtime_reload_version = d.pop("last_runtime_reload_version", UNSET)

        _last_runtime_reload_projection = d.pop("last_runtime_reload_projection", UNSET)
        last_runtime_reload_projection: AppSecretResponseLastRuntimeReloadProjection | Unset
        if isinstance(_last_runtime_reload_projection, Unset):
            last_runtime_reload_projection = UNSET
        else:
            last_runtime_reload_projection = check_app_secret_response_last_runtime_reload_projection(
                _last_runtime_reload_projection
            )

        _last_runtime_reload_signal = d.pop("last_runtime_reload_signal", UNSET)
        last_runtime_reload_signal: AppSecretResponseLastRuntimeReloadSignal | Unset
        if isinstance(_last_runtime_reload_signal, Unset):
            last_runtime_reload_signal = UNSET
        else:
            last_runtime_reload_signal = check_app_secret_response_last_runtime_reload_signal(
                _last_runtime_reload_signal
            )

        _last_runtime_reload_at = d.pop("last_runtime_reload_at", UNSET)
        last_runtime_reload_at: datetime.datetime | Unset
        if isinstance(_last_runtime_reload_at, Unset):
            last_runtime_reload_at = UNSET
        else:
            last_runtime_reload_at = datetime.datetime.fromisoformat(_last_runtime_reload_at)

        _last_runtime_reload_error_code = d.pop("last_runtime_reload_error_code", UNSET)
        last_runtime_reload_error_code: AppSecretResponseLastRuntimeReloadErrorCode | Unset
        if isinstance(_last_runtime_reload_error_code, Unset):
            last_runtime_reload_error_code = UNSET
        else:
            last_runtime_reload_error_code = check_app_secret_response_last_runtime_reload_error_code(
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

        synced_by = d.pop("synced_by", UNSET)

        app_secret_response = cls(
            key=key,
            scope=scope,
            secret_class=secret_class,
            created_at=created_at,
            updated_at=updated_at,
            delivery_version=delivery_version,
            delivery_status=delivery_status,
            value_changed_at=value_changed_at,
            config_change=config_change,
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
            synced_by=synced_by,
        )

        app_secret_response.additional_properties = d
        return app_secret_response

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
