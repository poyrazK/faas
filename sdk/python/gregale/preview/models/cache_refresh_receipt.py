from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.cache_refresh_receipt_state import CacheRefreshReceiptState, check_cache_refresh_receipt_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.cache_cutover_activity import CacheCutoverActivity
    from ..models.cache_refresh_undo import CacheRefreshUndo
    from ..models.runtime_policy_component_status import RuntimePolicyComponentStatus


T = TypeVar("T", bound="CacheRefreshReceipt")


@_attrs_define
class CacheRefreshReceipt:
    """The outcome of a cache refresh or restore, including gateway confirmation when available."""

    id: UUID
    host: str
    path: str
    state: CacheRefreshReceiptState
    allow_wake: bool
    woke_app: bool
    created_at: datetime.datetime
    rule_id: str | Unset = UNSET
    """Primary cache rule used to read the receipt or request undo."""
    deployment_id: UUID | Unset = UNSET
    """Deployment verified by an automatic refresh."""
    paths: list[str] | Unset = UNSET
    """All selected paths, including the primary path, for a grouped refresh."""
    expected_release_id: str | Unset = UNSET
    """The release ID the caller asked Gregale to verify."""
    observed_release_id: str | Unset = UNSET
    """The valid release ID returned by the failed route when it differs from the expected ID."""
    failed_path: str | Unset = UNSET
    """Path that prevented the group from publishing, when known."""
    reason: str | Unset = UNSET
    """Reason for a failed or no-longer-current replacement."""
    published_at: datetime.datetime | Unset = UNSET
    """When the replacement entered the gateway publication ledger."""
    prepared_at: datetime.datetime | Unset = UNSET
    """When the responses used by this receipt were prepared."""
    cutover_at: datetime.datetime | Unset = UNSET
    """When the deployment took all production traffic."""
    first_minute: CacheCutoverActivity | Unset = UNSET
    """Sampled gateway estimates for eligible GET responses in the first minute after a production cache cutover."""
    confirmed_at: datetime.datetime | Unset = UNSET
    """When the serving gateways had all acknowledged the replacement."""
    fresh_until: datetime.datetime | Unset = UNSET
    revision: int | Unset = UNSET
    gateway_progress: RuntimePolicyComponentStatus | Unset = UNSET
    """Fresh serving-gateway status for a policy component with explicit scope. Its desired revision is meaningful
    within that component's ledger or filtered projection."""
    undo: CacheRefreshUndo | Unset = UNSET
    """An available prior response snapshot and the deadline for restoring it."""
    restored_from_receipt_id: UUID | Unset = UNSET
    """Receipt whose cached responses were restored."""
    retry_of_receipt_id: UUID | Unset = UNSET
    """The failed production refresh attempt that this receipt retries."""
    retry_available: bool | Unset = UNSET
    """Whether the failed attempt is eligible to be retried on its production deployment."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = str(self.id)

        host = self.host

        path = self.path

        state: str = self.state

        allow_wake = self.allow_wake

        woke_app = self.woke_app

        created_at = self.created_at.isoformat()

        rule_id = self.rule_id

        deployment_id: str | Unset = UNSET
        if not isinstance(self.deployment_id, Unset):
            deployment_id = str(self.deployment_id)

        paths: list[str] | Unset = UNSET
        if not isinstance(self.paths, Unset):
            paths = self.paths

        expected_release_id = self.expected_release_id

        observed_release_id = self.observed_release_id

        failed_path = self.failed_path

        reason = self.reason

        published_at: str | Unset = UNSET
        if not isinstance(self.published_at, Unset):
            published_at = self.published_at.isoformat()

        prepared_at: str | Unset = UNSET
        if not isinstance(self.prepared_at, Unset):
            prepared_at = self.prepared_at.isoformat()

        cutover_at: str | Unset = UNSET
        if not isinstance(self.cutover_at, Unset):
            cutover_at = self.cutover_at.isoformat()

        first_minute: dict[str, Any] | Unset = UNSET
        if not isinstance(self.first_minute, Unset):
            first_minute = self.first_minute.to_dict()

        confirmed_at: str | Unset = UNSET
        if not isinstance(self.confirmed_at, Unset):
            confirmed_at = self.confirmed_at.isoformat()

        fresh_until: str | Unset = UNSET
        if not isinstance(self.fresh_until, Unset):
            fresh_until = self.fresh_until.isoformat()

        revision = self.revision

        gateway_progress: dict[str, Any] | Unset = UNSET
        if not isinstance(self.gateway_progress, Unset):
            gateway_progress = self.gateway_progress.to_dict()

        undo: dict[str, Any] | Unset = UNSET
        if not isinstance(self.undo, Unset):
            undo = self.undo.to_dict()

        restored_from_receipt_id: str | Unset = UNSET
        if not isinstance(self.restored_from_receipt_id, Unset):
            restored_from_receipt_id = str(self.restored_from_receipt_id)

        retry_of_receipt_id: str | Unset = UNSET
        if not isinstance(self.retry_of_receipt_id, Unset):
            retry_of_receipt_id = str(self.retry_of_receipt_id)

        retry_available = self.retry_available

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "host": host,
                "path": path,
                "state": state,
                "allow_wake": allow_wake,
                "woke_app": woke_app,
                "created_at": created_at,
            }
        )
        if rule_id is not UNSET:
            field_dict["rule_id"] = rule_id
        if deployment_id is not UNSET:
            field_dict["deployment_id"] = deployment_id
        if paths is not UNSET:
            field_dict["paths"] = paths
        if expected_release_id is not UNSET:
            field_dict["expected_release_id"] = expected_release_id
        if observed_release_id is not UNSET:
            field_dict["observed_release_id"] = observed_release_id
        if failed_path is not UNSET:
            field_dict["failed_path"] = failed_path
        if reason is not UNSET:
            field_dict["reason"] = reason
        if published_at is not UNSET:
            field_dict["published_at"] = published_at
        if prepared_at is not UNSET:
            field_dict["prepared_at"] = prepared_at
        if cutover_at is not UNSET:
            field_dict["cutover_at"] = cutover_at
        if first_minute is not UNSET:
            field_dict["first_minute"] = first_minute
        if confirmed_at is not UNSET:
            field_dict["confirmed_at"] = confirmed_at
        if fresh_until is not UNSET:
            field_dict["fresh_until"] = fresh_until
        if revision is not UNSET:
            field_dict["revision"] = revision
        if gateway_progress is not UNSET:
            field_dict["gateway_progress"] = gateway_progress
        if undo is not UNSET:
            field_dict["undo"] = undo
        if restored_from_receipt_id is not UNSET:
            field_dict["restored_from_receipt_id"] = restored_from_receipt_id
        if retry_of_receipt_id is not UNSET:
            field_dict["retry_of_receipt_id"] = retry_of_receipt_id
        if retry_available is not UNSET:
            field_dict["retry_available"] = retry_available

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.cache_cutover_activity import CacheCutoverActivity
        from ..models.cache_refresh_undo import CacheRefreshUndo
        from ..models.runtime_policy_component_status import RuntimePolicyComponentStatus

        d = dict(src_dict)
        id = UUID(d.pop("id"))

        host = d.pop("host")

        path = d.pop("path")

        state = check_cache_refresh_receipt_state(d.pop("state"))

        allow_wake = d.pop("allow_wake")

        woke_app = d.pop("woke_app")

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        rule_id = d.pop("rule_id", UNSET)

        _deployment_id = d.pop("deployment_id", UNSET)
        deployment_id: UUID | Unset
        if isinstance(_deployment_id, Unset):
            deployment_id = UNSET
        else:
            deployment_id = UUID(_deployment_id)

        paths = cast(list[str], d.pop("paths", UNSET))

        expected_release_id = d.pop("expected_release_id", UNSET)

        observed_release_id = d.pop("observed_release_id", UNSET)

        failed_path = d.pop("failed_path", UNSET)

        reason = d.pop("reason", UNSET)

        _published_at = d.pop("published_at", UNSET)
        published_at: datetime.datetime | Unset
        if isinstance(_published_at, Unset):
            published_at = UNSET
        else:
            published_at = datetime.datetime.fromisoformat(_published_at)

        _prepared_at = d.pop("prepared_at", UNSET)
        prepared_at: datetime.datetime | Unset
        if isinstance(_prepared_at, Unset):
            prepared_at = UNSET
        else:
            prepared_at = datetime.datetime.fromisoformat(_prepared_at)

        _cutover_at = d.pop("cutover_at", UNSET)
        cutover_at: datetime.datetime | Unset
        if isinstance(_cutover_at, Unset):
            cutover_at = UNSET
        else:
            cutover_at = datetime.datetime.fromisoformat(_cutover_at)

        _first_minute = d.pop("first_minute", UNSET)
        first_minute: CacheCutoverActivity | Unset
        if isinstance(_first_minute, Unset):
            first_minute = UNSET
        else:
            first_minute = CacheCutoverActivity.from_dict(_first_minute)

        _confirmed_at = d.pop("confirmed_at", UNSET)
        confirmed_at: datetime.datetime | Unset
        if isinstance(_confirmed_at, Unset):
            confirmed_at = UNSET
        else:
            confirmed_at = datetime.datetime.fromisoformat(_confirmed_at)

        _fresh_until = d.pop("fresh_until", UNSET)
        fresh_until: datetime.datetime | Unset
        if isinstance(_fresh_until, Unset):
            fresh_until = UNSET
        else:
            fresh_until = datetime.datetime.fromisoformat(_fresh_until)

        revision = d.pop("revision", UNSET)

        _gateway_progress = d.pop("gateway_progress", UNSET)
        gateway_progress: RuntimePolicyComponentStatus | Unset
        if isinstance(_gateway_progress, Unset):
            gateway_progress = UNSET
        else:
            gateway_progress = RuntimePolicyComponentStatus.from_dict(_gateway_progress)

        _undo = d.pop("undo", UNSET)
        undo: CacheRefreshUndo | Unset
        if isinstance(_undo, Unset):
            undo = UNSET
        else:
            undo = CacheRefreshUndo.from_dict(_undo)

        _restored_from_receipt_id = d.pop("restored_from_receipt_id", UNSET)
        restored_from_receipt_id: UUID | Unset
        if isinstance(_restored_from_receipt_id, Unset):
            restored_from_receipt_id = UNSET
        else:
            restored_from_receipt_id = UUID(_restored_from_receipt_id)

        _retry_of_receipt_id = d.pop("retry_of_receipt_id", UNSET)
        retry_of_receipt_id: UUID | Unset
        if isinstance(_retry_of_receipt_id, Unset):
            retry_of_receipt_id = UNSET
        else:
            retry_of_receipt_id = UUID(_retry_of_receipt_id)

        retry_available = d.pop("retry_available", UNSET)

        cache_refresh_receipt = cls(
            id=id,
            host=host,
            path=path,
            state=state,
            allow_wake=allow_wake,
            woke_app=woke_app,
            created_at=created_at,
            rule_id=rule_id,
            deployment_id=deployment_id,
            paths=paths,
            expected_release_id=expected_release_id,
            observed_release_id=observed_release_id,
            failed_path=failed_path,
            reason=reason,
            published_at=published_at,
            prepared_at=prepared_at,
            cutover_at=cutover_at,
            first_minute=first_minute,
            confirmed_at=confirmed_at,
            fresh_until=fresh_until,
            revision=revision,
            gateway_progress=gateway_progress,
            undo=undo,
            restored_from_receipt_id=restored_from_receipt_id,
            retry_of_receipt_id=retry_of_receipt_id,
            retry_available=retry_available,
        )

        cache_refresh_receipt.additional_properties = d
        return cache_refresh_receipt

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
