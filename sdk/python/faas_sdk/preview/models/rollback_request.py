from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

T = TypeVar("T", bound="RollbackRequest")


@_attrs_define
class RollbackRequest:
    """Body for POST /v1/apps/{slug}/rollback. All fields optional. Without a body the handler falls back to rolling back
    to the most-recent superseded deployment (pre-#976 behaviour). With `target_deployment_id` set, the handler
    validates that the named deployment belongs to this app and is superseded or live with zero traffic.

    """

    target_deployment_id: UUID | Unset = UNSET
    """The UUID or vN of the deployment to promote back to 'live'. Must belong to the same app as the URL slug, and
    be superseded or live with zero traffic. Nil/empty falls back to the most-recent superseded deployment (legacy
    behaviour)."""
    alert_rule_id: UUID | Unset = UNSET
    """When set, the handler stamps the deployment_audit row's alert_rule_id column with this UUID so an operator
    can cross-link the audit timeline back to /dashboard/alerts/{id}. Wire-additive; the field is ignored when
    nil/empty. Only privileged in-process callers (the metering service ActionDispatcher) set this; the API does not
    enforce role because the endpoint already requires MFA + ScopesDeployWrite."""
    expected_current_deployment_id: UUID | Unset = UNSET
    """Exact current deployment UUID or vN. Together with an explicit target starts the checked asynchronous
    workflow and returns rollback_operation. Rejects a changed current deployment instead of selecting another one.
   """
    promotion_attempt_id: str | Unset = UNSET
    """Retained failed promotion for the exact checked rollback pair. Requires Rollback-Attempt-ID and uses the
    failure's GET for verification after cutover."""
    comparison_id: UUID | Unset = UNSET
    """With promotion_attempt_id, restore the exact predecessor of the comparison repair after an attributed
    production GET failure. Requires the comparison's stable Rollback-Attempt-ID."""
    restore_last_passing: bool | Unset = UNSET
    """With promotion_attempt_id, require retained production checks to confirm the explicit target as the last
    passing release for the same GET."""
    reason: str | Unset = UNSET
    """One-line reason for an exact checked rollback. Cannot be combined with alert_rule_id."""
    acknowledge_releases: bool | Unset = UNSET
    """Roll back although release commands ran after the target last served. Rollback does not undo them. Without
    it such a rollback is refused with rollback_crosses_release, which lists them. Automated rollbacks never set it.
   """
    restore_databases: bool | Unset = UNSET
    """Also restore the managed PostgreSQL database the crossed release commands migrated to just before the
    earliest of them, and switch the app to that copy. Requires acknowledge_releases and the postgres:manage scope;
    cannot be combined with expected_current_deployment_id. The response carries database_switch; the code rollback
    happens inside it while the app is fenced."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        target_deployment_id: str | Unset = UNSET
        if not isinstance(self.target_deployment_id, Unset):
            target_deployment_id = str(self.target_deployment_id)

        alert_rule_id: str | Unset = UNSET
        if not isinstance(self.alert_rule_id, Unset):
            alert_rule_id = str(self.alert_rule_id)

        expected_current_deployment_id: str | Unset = UNSET
        if not isinstance(self.expected_current_deployment_id, Unset):
            expected_current_deployment_id = str(self.expected_current_deployment_id)

        promotion_attempt_id = self.promotion_attempt_id

        comparison_id: str | Unset = UNSET
        if not isinstance(self.comparison_id, Unset):
            comparison_id = str(self.comparison_id)

        restore_last_passing = self.restore_last_passing

        reason = self.reason

        acknowledge_releases = self.acknowledge_releases

        restore_databases = self.restore_databases

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update({})
        if target_deployment_id is not UNSET:
            field_dict["target_deployment_id"] = target_deployment_id
        if alert_rule_id is not UNSET:
            field_dict["alert_rule_id"] = alert_rule_id
        if expected_current_deployment_id is not UNSET:
            field_dict["expected_current_deployment_id"] = expected_current_deployment_id
        if promotion_attempt_id is not UNSET:
            field_dict["promotion_attempt_id"] = promotion_attempt_id
        if comparison_id is not UNSET:
            field_dict["comparison_id"] = comparison_id
        if restore_last_passing is not UNSET:
            field_dict["restore_last_passing"] = restore_last_passing
        if reason is not UNSET:
            field_dict["reason"] = reason
        if acknowledge_releases is not UNSET:
            field_dict["acknowledge_releases"] = acknowledge_releases
        if restore_databases is not UNSET:
            field_dict["restore_databases"] = restore_databases

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        _target_deployment_id = d.pop("target_deployment_id", UNSET)
        target_deployment_id: UUID | Unset
        if isinstance(_target_deployment_id, Unset):
            target_deployment_id = UNSET
        else:
            target_deployment_id = UUID(_target_deployment_id)

        _alert_rule_id = d.pop("alert_rule_id", UNSET)
        alert_rule_id: UUID | Unset
        if isinstance(_alert_rule_id, Unset):
            alert_rule_id = UNSET
        else:
            alert_rule_id = UUID(_alert_rule_id)

        _expected_current_deployment_id = d.pop("expected_current_deployment_id", UNSET)
        expected_current_deployment_id: UUID | Unset
        if isinstance(_expected_current_deployment_id, Unset):
            expected_current_deployment_id = UNSET
        else:
            expected_current_deployment_id = UUID(_expected_current_deployment_id)

        promotion_attempt_id = d.pop("promotion_attempt_id", UNSET)

        _comparison_id = d.pop("comparison_id", UNSET)
        comparison_id: UUID | Unset
        if isinstance(_comparison_id, Unset):
            comparison_id = UNSET
        else:
            comparison_id = UUID(_comparison_id)

        restore_last_passing = d.pop("restore_last_passing", UNSET)

        reason = d.pop("reason", UNSET)

        acknowledge_releases = d.pop("acknowledge_releases", UNSET)

        restore_databases = d.pop("restore_databases", UNSET)

        rollback_request = cls(
            target_deployment_id=target_deployment_id,
            alert_rule_id=alert_rule_id,
            expected_current_deployment_id=expected_current_deployment_id,
            promotion_attempt_id=promotion_attempt_id,
            comparison_id=comparison_id,
            restore_last_passing=restore_last_passing,
            reason=reason,
            acknowledge_releases=acknowledge_releases,
            restore_databases=restore_databases,
        )

        rollback_request.additional_properties = d
        return rollback_request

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
