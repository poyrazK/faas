from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.org_move_response import OrgMoveResponse


T = TypeVar("T", bound="OrgConvertResponse")


@_attrs_define
class OrgConvertResponse:
    """What a conversion moved into the personal account, one move per project or standalone app."""

    org: str
    """Slug of the converted organization."""
    personal_org: str
    """Slug of the caller's personal account."""
    moves: list[OrgMoveResponse]
    revoked_keys: int
    """How many of the organization's API keys were revoked, or would be on a dry run."""
    dry_run: bool | Unset = UNSET
    """Set when nothing changed."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        org = self.org

        personal_org = self.personal_org

        moves = []
        for moves_item_data in self.moves:
            moves_item = moves_item_data.to_dict()
            moves.append(moves_item)

        revoked_keys = self.revoked_keys

        dry_run = self.dry_run

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "org": org,
                "personal_org": personal_org,
                "moves": moves,
                "revoked_keys": revoked_keys,
            }
        )
        if dry_run is not UNSET:
            field_dict["dry_run"] = dry_run

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.org_move_response import OrgMoveResponse

        d = dict(src_dict)
        org = d.pop("org")

        personal_org = d.pop("personal_org")

        moves = []
        _moves = d.pop("moves")
        for moves_item_data in _moves:
            moves_item = OrgMoveResponse.from_dict(moves_item_data)

            moves.append(moves_item)

        revoked_keys = d.pop("revoked_keys")

        dry_run = d.pop("dry_run", UNSET)

        org_convert_response = cls(
            org=org,
            personal_org=personal_org,
            moves=moves,
            revoked_keys=revoked_keys,
            dry_run=dry_run,
        )

        org_convert_response.additional_properties = d
        return org_convert_response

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
