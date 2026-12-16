from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.email_domain_status import EmailDomainStatus, check_email_domain_status
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.email_dns_record import EmailDNSRecord


T = TypeVar("T", bound="EmailDomain")


@_attrs_define
class EmailDomain:
    """A sending domain. Status is pending until verified, then verified or disabled."""

    id: str
    name: str
    status: EmailDomainStatus
    created_at: datetime.datetime
    authorization_state: str | Unset = UNSET
    last_verified_at: datetime.datetime | Unset = UNSET
    records: list[EmailDNSRecord] | Unset = UNSET
    test: bool | Unset = UNSET
    """The account's Gregale test domain; sends only to the account's own verified address."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        name = self.name

        status: str = self.status

        created_at = self.created_at.isoformat()

        authorization_state = self.authorization_state

        last_verified_at: str | Unset = UNSET
        if not isinstance(self.last_verified_at, Unset):
            last_verified_at = self.last_verified_at.isoformat()

        records: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.records, Unset):
            records = []
            for records_item_data in self.records:
                records_item = records_item_data.to_dict()
                records.append(records_item)

        test = self.test

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "name": name,
                "status": status,
                "created_at": created_at,
            }
        )
        if authorization_state is not UNSET:
            field_dict["authorization_state"] = authorization_state
        if last_verified_at is not UNSET:
            field_dict["last_verified_at"] = last_verified_at
        if records is not UNSET:
            field_dict["records"] = records
        if test is not UNSET:
            field_dict["test"] = test

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.email_dns_record import EmailDNSRecord

        d = dict(src_dict)
        id = d.pop("id")

        name = d.pop("name")

        status = check_email_domain_status(d.pop("status"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        authorization_state = d.pop("authorization_state", UNSET)

        _last_verified_at = d.pop("last_verified_at", UNSET)
        last_verified_at: datetime.datetime | Unset
        if isinstance(_last_verified_at, Unset):
            last_verified_at = UNSET
        else:
            last_verified_at = datetime.datetime.fromisoformat(_last_verified_at)

        _records = d.pop("records", UNSET)
        records: list[EmailDNSRecord] | Unset = UNSET
        if _records is not UNSET:
            records = []
            for records_item_data in _records:
                records_item = EmailDNSRecord.from_dict(records_item_data)

                records.append(records_item)

        test = d.pop("test", UNSET)

        email_domain = cls(
            id=id,
            name=name,
            status=status,
            created_at=created_at,
            authorization_state=authorization_state,
            last_verified_at=last_verified_at,
            records=records,
            test=test,
        )

        email_domain.additional_properties = d
        return email_domain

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
