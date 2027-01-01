from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.account_trace_agent_run import AccountTraceAgentRun
    from ..models.account_trace_invocation import AccountTraceInvocation
    from ..models.account_trace_lookup_error import AccountTraceLookupError
    from ..models.account_trace_match import AccountTraceMatch
    from ..models.debug_telemetry_span import DebugTelemetrySpan
    from ..models.log_query_event import LogQueryEvent


T = TypeVar("T", bound="AccountTraceLookupResponse")


@_attrs_define
class AccountTraceLookupResponse:
    """Tenant-scoped distributed-trace correlation envelope."""

    trace_id: str
    generated_at: datetime.datetime
    limit: int
    matches: list[AccountTraceMatch]
    invocations: list[AccountTraceInvocation]
    logs: list[LogQueryEvent]
    logs_truncated: bool
    spans: list[DebugTelemetrySpan]
    spans_truncated: bool
    agent_runs: list[AccountTraceAgentRun] | Unset = UNSET
    """The hosted agent runs of the trace."""
    partial: bool | Unset = UNSET
    errors: list[AccountTraceLookupError] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        trace_id = self.trace_id

        generated_at = self.generated_at.isoformat()

        limit = self.limit

        matches = []
        for matches_item_data in self.matches:
            matches_item = matches_item_data.to_dict()
            matches.append(matches_item)

        invocations = []
        for invocations_item_data in self.invocations:
            invocations_item = invocations_item_data.to_dict()
            invocations.append(invocations_item)

        logs = []
        for logs_item_data in self.logs:
            logs_item = logs_item_data.to_dict()
            logs.append(logs_item)

        logs_truncated = self.logs_truncated

        spans = []
        for spans_item_data in self.spans:
            spans_item = spans_item_data.to_dict()
            spans.append(spans_item)

        spans_truncated = self.spans_truncated

        agent_runs: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.agent_runs, Unset):
            agent_runs = []
            for agent_runs_item_data in self.agent_runs:
                agent_runs_item = agent_runs_item_data.to_dict()
                agent_runs.append(agent_runs_item)

        partial = self.partial

        errors: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.errors, Unset):
            errors = []
            for errors_item_data in self.errors:
                errors_item = errors_item_data.to_dict()
                errors.append(errors_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "trace_id": trace_id,
                "generated_at": generated_at,
                "limit": limit,
                "matches": matches,
                "invocations": invocations,
                "logs": logs,
                "logs_truncated": logs_truncated,
                "spans": spans,
                "spans_truncated": spans_truncated,
            }
        )
        if agent_runs is not UNSET:
            field_dict["agent_runs"] = agent_runs
        if partial is not UNSET:
            field_dict["partial"] = partial
        if errors is not UNSET:
            field_dict["errors"] = errors

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.account_trace_agent_run import AccountTraceAgentRun
        from ..models.account_trace_invocation import AccountTraceInvocation
        from ..models.account_trace_lookup_error import AccountTraceLookupError
        from ..models.account_trace_match import AccountTraceMatch
        from ..models.debug_telemetry_span import DebugTelemetrySpan
        from ..models.log_query_event import LogQueryEvent

        d = dict(src_dict)
        trace_id = d.pop("trace_id")

        generated_at = datetime.datetime.fromisoformat(d.pop("generated_at"))

        limit = d.pop("limit")

        matches = []
        _matches = d.pop("matches")
        for matches_item_data in _matches:
            matches_item = AccountTraceMatch.from_dict(matches_item_data)

            matches.append(matches_item)

        invocations = []
        _invocations = d.pop("invocations")
        for invocations_item_data in _invocations:
            invocations_item = AccountTraceInvocation.from_dict(invocations_item_data)

            invocations.append(invocations_item)

        logs = []
        _logs = d.pop("logs")
        for logs_item_data in _logs:
            logs_item = LogQueryEvent.from_dict(logs_item_data)

            logs.append(logs_item)

        logs_truncated = d.pop("logs_truncated")

        spans = []
        _spans = d.pop("spans")
        for spans_item_data in _spans:
            spans_item = DebugTelemetrySpan.from_dict(spans_item_data)

            spans.append(spans_item)

        spans_truncated = d.pop("spans_truncated")

        _agent_runs = d.pop("agent_runs", UNSET)
        agent_runs: list[AccountTraceAgentRun] | Unset = UNSET
        if _agent_runs is not UNSET:
            agent_runs = []
            for agent_runs_item_data in _agent_runs:
                agent_runs_item = AccountTraceAgentRun.from_dict(agent_runs_item_data)

                agent_runs.append(agent_runs_item)

        partial = d.pop("partial", UNSET)

        _errors = d.pop("errors", UNSET)
        errors: list[AccountTraceLookupError] | Unset = UNSET
        if _errors is not UNSET:
            errors = []
            for errors_item_data in _errors:
                errors_item = AccountTraceLookupError.from_dict(errors_item_data)

                errors.append(errors_item)

        account_trace_lookup_response = cls(
            trace_id=trace_id,
            generated_at=generated_at,
            limit=limit,
            matches=matches,
            invocations=invocations,
            logs=logs,
            logs_truncated=logs_truncated,
            spans=spans,
            spans_truncated=spans_truncated,
            agent_runs=agent_runs,
            partial=partial,
            errors=errors,
        )

        account_trace_lookup_response.additional_properties = d
        return account_trace_lookup_response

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
