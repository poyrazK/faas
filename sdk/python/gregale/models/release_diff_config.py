from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.release_diff_config_evidence import ReleaseDiffConfigEvidence
    from ..models.release_diff_key import ReleaseDiffKey


T = TypeVar("T", bound="ReleaseDiffConfig")


@_attrs_define
class ReleaseDiffConfig:
    """How the effective startup configuration differs by key, or how the retained app configuration revisions differ."""

    known: bool
    """False when the releases lack comparable configuration evidence."""
    variables: list[ReleaseDiffKey]
    secrets: list[ReleaseDiffKey]
    note: str | Unset = UNSET
    from_evidence: ReleaseDiffConfigEvidence | Unset = UNSET
    """The evidence used for one side of the configuration comparison."""
    to_evidence: ReleaseDiffConfigEvidence | Unset = UNSET
    """The evidence used for one side of the configuration comparison."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        known = self.known

        variables = []
        for variables_item_data in self.variables:
            variables_item = variables_item_data.to_dict()
            variables.append(variables_item)

        secrets = []
        for secrets_item_data in self.secrets:
            secrets_item = secrets_item_data.to_dict()
            secrets.append(secrets_item)

        note = self.note

        from_evidence: dict[str, Any] | Unset = UNSET
        if not isinstance(self.from_evidence, Unset):
            from_evidence = self.from_evidence.to_dict()

        to_evidence: dict[str, Any] | Unset = UNSET
        if not isinstance(self.to_evidence, Unset):
            to_evidence = self.to_evidence.to_dict()

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "known": known,
                "variables": variables,
                "secrets": secrets,
            }
        )
        if note is not UNSET:
            field_dict["note"] = note
        if from_evidence is not UNSET:
            field_dict["from_evidence"] = from_evidence
        if to_evidence is not UNSET:
            field_dict["to_evidence"] = to_evidence

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.release_diff_config_evidence import ReleaseDiffConfigEvidence
        from ..models.release_diff_key import ReleaseDiffKey

        d = dict(src_dict)
        known = d.pop("known")

        variables = []
        _variables = d.pop("variables")
        for variables_item_data in _variables:
            variables_item = ReleaseDiffKey.from_dict(variables_item_data)

            variables.append(variables_item)

        secrets = []
        _secrets = d.pop("secrets")
        for secrets_item_data in _secrets:
            secrets_item = ReleaseDiffKey.from_dict(secrets_item_data)

            secrets.append(secrets_item)

        note = d.pop("note", UNSET)

        _from_evidence = d.pop("from_evidence", UNSET)
        from_evidence: ReleaseDiffConfigEvidence | Unset
        if isinstance(_from_evidence, Unset):
            from_evidence = UNSET
        else:
            from_evidence = ReleaseDiffConfigEvidence.from_dict(_from_evidence)

        _to_evidence = d.pop("to_evidence", UNSET)
        to_evidence: ReleaseDiffConfigEvidence | Unset
        if isinstance(_to_evidence, Unset):
            to_evidence = UNSET
        else:
            to_evidence = ReleaseDiffConfigEvidence.from_dict(_to_evidence)

        release_diff_config = cls(
            known=known,
            variables=variables,
            secrets=secrets,
            note=note,
            from_evidence=from_evidence,
            to_evidence=to_evidence,
        )

        release_diff_config.additional_properties = d
        return release_diff_config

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
