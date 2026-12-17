from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define

from ..types import UNSET, Unset

T = TypeVar("T", bound="AppRollbackUndoRequest")


@_attrs_define
class AppRollbackUndoRequest:
    """The reviewed routing audit ID and cutover options for reversing a checked rollback."""

    expected_audit_id: str
    """Routing audit ID of the original checked rollback from the preview."""
    cutover_within_seconds: int | Unset = UNSET
    """Server-side time limit in seconds from admission to routing for a checked code rollback. Omit to leave the
    cutover period unlimited."""
    verify: bool | Unset = UNSET
    verify_before_cutover: bool | Unset = UNSET
    """Probe the prepared revision before moving traffic. Requires verify."""

    def to_dict(self) -> dict[str, Any]:
        expected_audit_id = self.expected_audit_id

        cutover_within_seconds = self.cutover_within_seconds

        verify = self.verify

        verify_before_cutover = self.verify_before_cutover

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "expected_audit_id": expected_audit_id,
            }
        )
        if cutover_within_seconds is not UNSET:
            field_dict["cutover_within_seconds"] = cutover_within_seconds
        if verify is not UNSET:
            field_dict["verify"] = verify
        if verify_before_cutover is not UNSET:
            field_dict["verify_before_cutover"] = verify_before_cutover

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        expected_audit_id = d.pop("expected_audit_id")

        cutover_within_seconds = d.pop("cutover_within_seconds", UNSET)

        verify = d.pop("verify", UNSET)

        verify_before_cutover = d.pop("verify_before_cutover", UNSET)

        app_rollback_undo_request = cls(
            expected_audit_id=expected_audit_id,
            cutover_within_seconds=cutover_within_seconds,
            verify=verify,
            verify_before_cutover=verify_before_cutover,
        )

        return app_rollback_undo_request
