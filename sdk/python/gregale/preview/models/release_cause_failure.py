from __future__ import annotations

from collections.abc import Mapping
from typing import Any, TypeVar
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.release_cause_failure_kind import ReleaseCauseFailureKind, check_release_cause_failure_kind
from ..types import UNSET, Unset

T = TypeVar("T", bound="ReleaseCauseFailure")


@_attrs_define
class ReleaseCauseFailure:
    """An error the release before did not raise, or a route that got worse."""

    kind: ReleaseCauseFailureKind
    title: str
    issue_id: UUID | Unset = UNSET
    events: int | Unset = UNSET
    file: str | Unset = UNSET
    line: int | Unset = UNSET
    route: str | Unset = UNSET
    requests: int | Unset = UNSET
    server_errors: int | Unset = UNSET
    p95_ms: int | Unset = UNSET
    baseline_p95_ms: int | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        kind: str = self.kind

        title = self.title

        issue_id: str | Unset = UNSET
        if not isinstance(self.issue_id, Unset):
            issue_id = str(self.issue_id)

        events = self.events

        file = self.file

        line = self.line

        route = self.route

        requests = self.requests

        server_errors = self.server_errors

        p95_ms = self.p95_ms

        baseline_p95_ms = self.baseline_p95_ms

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "kind": kind,
                "title": title,
            }
        )
        if issue_id is not UNSET:
            field_dict["issue_id"] = issue_id
        if events is not UNSET:
            field_dict["events"] = events
        if file is not UNSET:
            field_dict["file"] = file
        if line is not UNSET:
            field_dict["line"] = line
        if route is not UNSET:
            field_dict["route"] = route
        if requests is not UNSET:
            field_dict["requests"] = requests
        if server_errors is not UNSET:
            field_dict["server_errors"] = server_errors
        if p95_ms is not UNSET:
            field_dict["p95_ms"] = p95_ms
        if baseline_p95_ms is not UNSET:
            field_dict["baseline_p95_ms"] = baseline_p95_ms

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        d = dict(src_dict)
        kind = check_release_cause_failure_kind(d.pop("kind"))

        title = d.pop("title")

        _issue_id = d.pop("issue_id", UNSET)
        issue_id: UUID | Unset
        if isinstance(_issue_id, Unset):
            issue_id = UNSET
        else:
            issue_id = UUID(_issue_id)

        events = d.pop("events", UNSET)

        file = d.pop("file", UNSET)

        line = d.pop("line", UNSET)

        route = d.pop("route", UNSET)

        requests = d.pop("requests", UNSET)

        server_errors = d.pop("server_errors", UNSET)

        p95_ms = d.pop("p95_ms", UNSET)

        baseline_p95_ms = d.pop("baseline_p95_ms", UNSET)

        release_cause_failure = cls(
            kind=kind,
            title=title,
            issue_id=issue_id,
            events=events,
            file=file,
            line=line,
            route=route,
            requests=requests,
            server_errors=server_errors,
            p95_ms=p95_ms,
            baseline_p95_ms=baseline_p95_ms,
        )

        release_cause_failure.additional_properties = d
        return release_cause_failure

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
