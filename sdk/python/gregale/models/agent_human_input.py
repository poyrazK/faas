from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast
from uuid import UUID

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.agent_human_input_state import AgentHumanInputState, check_agent_human_input_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.agent_human_answer_type_1 import AgentHumanAnswerType1
    from ..models.agent_human_input_fields_item import AgentHumanInputFieldsItem


T = TypeVar("T", bound="AgentHumanInput")


@_attrs_define
class AgentHumanInput:
    """A question from a hosted agent, its deadline and state, and the reply if answered."""

    input_id: UUID
    app: str
    thread_id: str
    state: AgentHumanInputState
    created_at: datetime.datetime
    expires_at: datetime.datetime
    question: str
    untrusted: bool
    closed_at: datetime.datetime | Unset = UNSET
    answer: AgentHumanAnswerType1 | str | Unset = UNSET
    """A nonblank reply, an exact choice, or a map of field names to string answers. Maximum 1120 bytes after RAP
    escaping. Do not submit secrets."""
    choices: list[str] | Unset = UNSET
    fields: list[AgentHumanInputFieldsItem] | Unset = UNSET
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        from ..models.agent_human_answer_type_1 import AgentHumanAnswerType1

        input_id = str(self.input_id)

        app = self.app

        thread_id = self.thread_id

        state: str = self.state

        created_at = self.created_at.isoformat()

        expires_at = self.expires_at.isoformat()

        question = self.question

        untrusted = self.untrusted

        closed_at: str | Unset = UNSET
        if not isinstance(self.closed_at, Unset):
            closed_at = self.closed_at.isoformat()

        answer: dict[str, Any] | str | Unset
        if isinstance(self.answer, Unset):
            answer = UNSET
        elif isinstance(self.answer, AgentHumanAnswerType1):
            answer = self.answer.to_dict()
        else:
            answer = self.answer

        choices: list[str] | Unset = UNSET
        if not isinstance(self.choices, Unset):
            choices = self.choices

        fields: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.fields, Unset):
            fields = []
            for fields_item_data in self.fields:
                fields_item = fields_item_data.to_dict()
                fields.append(fields_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "input_id": input_id,
                "app": app,
                "thread_id": thread_id,
                "state": state,
                "created_at": created_at,
                "expires_at": expires_at,
                "question": question,
                "untrusted": untrusted,
            }
        )
        if closed_at is not UNSET:
            field_dict["closed_at"] = closed_at
        if answer is not UNSET:
            field_dict["answer"] = answer
        if choices is not UNSET:
            field_dict["choices"] = choices
        if fields is not UNSET:
            field_dict["fields"] = fields

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.agent_human_answer_type_1 import AgentHumanAnswerType1
        from ..models.agent_human_input_fields_item import AgentHumanInputFieldsItem

        d = dict(src_dict)
        input_id = UUID(d.pop("input_id"))

        app = d.pop("app")

        thread_id = d.pop("thread_id")

        state = check_agent_human_input_state(d.pop("state"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        expires_at = datetime.datetime.fromisoformat(d.pop("expires_at"))

        question = d.pop("question")

        untrusted = d.pop("untrusted")

        _closed_at = d.pop("closed_at", UNSET)
        closed_at: datetime.datetime | Unset
        if isinstance(_closed_at, Unset):
            closed_at = UNSET
        else:
            closed_at = datetime.datetime.fromisoformat(_closed_at)

        def _parse_answer(data: object) -> AgentHumanAnswerType1 | str | Unset:
            if isinstance(data, Unset):
                return data
            try:
                if not isinstance(data, dict):
                    raise TypeError()
                componentsschemas_agent_human_answer_type_1 = AgentHumanAnswerType1.from_dict(data)

                return componentsschemas_agent_human_answer_type_1
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(AgentHumanAnswerType1 | str | Unset, data)

        answer = _parse_answer(d.pop("answer", UNSET))

        choices = cast(list[str], d.pop("choices", UNSET))

        _fields = d.pop("fields", UNSET)
        fields: list[AgentHumanInputFieldsItem] | Unset = UNSET
        if _fields is not UNSET:
            fields = []
            for fields_item_data in _fields:
                fields_item = AgentHumanInputFieldsItem.from_dict(fields_item_data)

                fields.append(fields_item)

        agent_human_input = cls(
            input_id=input_id,
            app=app,
            thread_id=thread_id,
            state=state,
            created_at=created_at,
            expires_at=expires_at,
            question=question,
            untrusted=untrusted,
            closed_at=closed_at,
            answer=answer,
            choices=choices,
            fields=fields,
        )

        agent_human_input.additional_properties = d
        return agent_human_input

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
