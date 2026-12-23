from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.data_apimcp_request_operation import DataAPIMCPRequestOperation, check_data_apimcp_request_operation
from ..types import UNSET, Unset

T = TypeVar("T", bound="DataAPIMCPRequest")


@_attrs_define
class DataAPIMCPRequest:
    """One MCP data tool operation forwarded to the Data API."""

    operation: DataAPIMCPRequestOperation
    schema: str | Unset = UNSET
    """Exposed schema (Accept-Profile); omit for the first."""
    relation: str | Unset = UNSET
    function: str | Unset = UNSET
    query: str | Unset = UNSET
    """PostgREST query string: select=, filters, order=, limit= (select defaults to 100, at most 1000)."""
    body: Any | Unset = UNSET
    """JSON rows or values to write, or a write RPC's arguments; at most 256 KiB. For sign_file, the optional sign
    options {expires_in, download}, at most 4 KiB."""
    upsert: bool | Unset = UNSET
    bucket: str | Unset = UNSET
    """sign_file: the storage bucket name, as in storage_objects.bucket."""
    file: str | Unset = UNSET
    """sign_file: the stored file name, as in storage_objects.name."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        operation: str = self.operation

        schema = self.schema

        relation = self.relation

        function = self.function

        query = self.query

        body = self.body

        upsert = self.upsert

        bucket = self.bucket

        file = self.file

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "operation": operation,
            }
        )
        if schema is not UNSET:
            field_dict["schema"] = schema
        if relation is not UNSET:
            field_dict["relation"] = relation
        if function is not UNSET:
            field_dict["function"] = function
        if query is not UNSET:
            field_dict["query"] = query
        if body is not UNSET:
            field_dict["body"] = body
        if upsert is not UNSET:
            field_dict["upsert"] = upsert
        if bucket is not UNSET:
            field_dict["bucket"] = bucket
        if file is not UNSET:
            field_dict["file"] = file

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        operation = check_data_apimcp_request_operation(d.pop("operation"))

        schema = d.pop("schema", UNSET)

        relation = d.pop("relation", UNSET)

        function = d.pop("function", UNSET)

        query = d.pop("query", UNSET)

        body = d.pop("body", UNSET)

        upsert = d.pop("upsert", UNSET)

        bucket = d.pop("bucket", UNSET)

        file = d.pop("file", UNSET)

        data_apimcp_request = cls(
            operation=operation,
            schema=schema,
            relation=relation,
            function=function,
            query=query,
            body=body,
            upsert=upsert,
            bucket=bucket,
            file=file,
        )

        data_apimcp_request.additional_properties = d
        return data_apimcp_request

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
