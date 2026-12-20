from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar, cast

from attrs import define as _attrs_define

if TYPE_CHECKING:
    from ..models.agent_human_answer_type_1 import AgentHumanAnswerType1


T = TypeVar("T", bound="AnswerAgentInputBody")


@_attrs_define
class AnswerAgentInputBody:
    answer: AgentHumanAnswerType1 | str
    """A nonblank reply, an exact choice, or a map of field names to string answers. Maximum 1120 bytes after RAP
    escaping. Do not submit secrets."""

    def to_dict(self) -> dict[str, Any]:
        from ..models.agent_human_answer_type_1 import AgentHumanAnswerType1

        answer: dict[str, Any] | str
        if isinstance(self.answer, AgentHumanAnswerType1):
            answer = self.answer.to_dict()
        else:
            answer = self.answer

        field_dict: dict[str, Any] = {}

        field_dict.update(
            {
                "answer": answer,
            }
        )

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.agent_human_answer_type_1 import AgentHumanAnswerType1

        d = dict(src_dict)

        def _parse_answer(data: object) -> AgentHumanAnswerType1 | str:
            try:
                if not isinstance(data, dict):
                    raise TypeError()
                componentsschemas_agent_human_answer_type_1 = AgentHumanAnswerType1.from_dict(data)

                return componentsschemas_agent_human_answer_type_1
            except (TypeError, ValueError, AttributeError, KeyError):
                pass
            return cast(AgentHumanAnswerType1 | str, data)

        answer = _parse_answer(d.pop("answer"))

        answer_agent_input_body = cls(
            answer=answer,
        )

        return answer_agent_input_body
