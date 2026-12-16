from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.preview_verification_diagnostics import PreviewVerificationDiagnostics


T = TypeVar("T", bound="PreviewVerificationResponse")


@_attrs_define
class PreviewVerificationResponse:
    """The response check recorded against a specific preview deployment and commit."""

    root_slug: str
    commit_sha: str
    deployment_id: str
    http_status: int
    verified: bool
    checked_at: datetime.datetime
    review_url: str | Unset = UNSET
    """Signed-in dashboard link to the exact deployment after a successful check."""
    checked_path: str | Unset = UNSET
    """Checked application path when it has no query parameters."""
    diagnostics: PreviewVerificationDiagnostics | Unset = UNSET
    """Signed-in evidence and read-only lookup for an automatic preview check's original failed response."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        root_slug = self.root_slug

        commit_sha = self.commit_sha

        deployment_id = self.deployment_id

        http_status = self.http_status

        verified = self.verified

        checked_at = self.checked_at.isoformat()

        review_url = self.review_url

        checked_path = self.checked_path

        diagnostics: dict[str, Any] | Unset = UNSET
        if not isinstance(self.diagnostics, Unset):
            diagnostics = self.diagnostics.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "root_slug": root_slug,
                "commit_sha": commit_sha,
                "deployment_id": deployment_id,
                "http_status": http_status,
                "verified": verified,
                "checked_at": checked_at,
            }
        )
        if review_url is not UNSET:
            field_dict["review_url"] = review_url
        if checked_path is not UNSET:
            field_dict["checked_path"] = checked_path
        if diagnostics is not UNSET:
            field_dict["diagnostics"] = diagnostics

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.preview_verification_diagnostics import PreviewVerificationDiagnostics

        d = dict(src_dict)
        root_slug = d.pop("root_slug")

        commit_sha = d.pop("commit_sha")

        deployment_id = d.pop("deployment_id")

        http_status = d.pop("http_status")

        verified = d.pop("verified")

        checked_at = datetime.datetime.fromisoformat(d.pop("checked_at"))

        review_url = d.pop("review_url", UNSET)

        checked_path = d.pop("checked_path", UNSET)

        _diagnostics = d.pop("diagnostics", UNSET)
        diagnostics: PreviewVerificationDiagnostics | Unset
        if isinstance(_diagnostics, Unset):
            diagnostics = UNSET
        else:
            diagnostics = PreviewVerificationDiagnostics.from_dict(_diagnostics)

        preview_verification_response = cls(
            root_slug=root_slug,
            commit_sha=commit_sha,
            deployment_id=deployment_id,
            http_status=http_status,
            verified=verified,
            checked_at=checked_at,
            review_url=review_url,
            checked_path=checked_path,
            diagnostics=diagnostics,
        )

        preview_verification_response.additional_properties = d
        return preview_verification_response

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
