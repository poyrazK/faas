from __future__ import annotations

import datetime
from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..models.sandbox_desktop_run_state import SandboxDesktopRunState, check_sandbox_desktop_run_state
from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.sandbox_browser_run_recipe import SandboxBrowserRunRecipe
    from ..models.sandbox_desktop_run_error import SandboxDesktopRunError
    from ..models.sandbox_desktop_run_file import SandboxDesktopRunFile
    from ..models.sandbox_desktop_run_help import SandboxDesktopRunHelp
    from ..models.sandbox_desktop_run_step import SandboxDesktopRunStep
    from ..models.sandbox_desktop_run_usage import SandboxDesktopRunUsage


T = TypeVar("T", bound="SandboxDesktopRun")


@_attrs_define
class SandboxDesktopRun:
    """A model's work on a goal in a sandbox session."""

    id: str
    sandbox_id: str
    state: SandboxDesktopRunState
    goal: str
    integration_id: str
    model: str
    max_steps: int
    steps: int
    usage: SandboxDesktopRunUsage
    """The model calls and tokens a run used."""
    created_at: datetime.datetime
    result_url: str
    view: str | Unset = UNSET
    confirm: str | Unset = UNSET
    start_url: str | Unset = UNSET
    schema: Any | Unset = UNSET
    answer: str | Unset = UNSET
    data: Any | Unset = UNSET
    error: SandboxDesktopRunError | Unset = UNSET
    """Why a model-driven run failed."""
    help_: SandboxDesktopRunHelp | Unset = UNSET
    """What a waiting run needs from a person."""
    finished_at: datetime.datetime | Unset = UNSET
    existing: bool | Unset = UNSET
    trace: list[SandboxDesktopRunStep] | Unset = UNSET
    files: list[SandboxDesktopRunFile] | Unset = UNSET
    files_left_out: int | Unset = UNSET
    files_error: str | Unset = UNSET
    files_expire_at: datetime.datetime | Unset = UNSET
    recipe: SandboxBrowserRunRecipe | Unset = UNSET
    """How the repeat of a saved browser run went."""
    goal_reached: bool | Unset = UNSET
    """Whether the model said the run reached its goal."""
    goal_problem: str | Unset = UNSET
    """What kept the run from its goal."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        id = self.id

        sandbox_id = self.sandbox_id

        state: str = self.state

        goal = self.goal

        integration_id = self.integration_id

        model = self.model

        max_steps = self.max_steps

        steps = self.steps

        usage = self.usage.to_dict()

        created_at = self.created_at.isoformat()

        result_url = self.result_url

        view = self.view

        confirm = self.confirm

        start_url = self.start_url

        schema = self.schema

        answer = self.answer

        data = self.data

        error: dict[str, Any] | Unset = UNSET
        if not isinstance(self.error, Unset):
            error = self.error.to_dict()

        help_: dict[str, Any] | Unset = UNSET
        if not isinstance(self.help_, Unset):
            help_ = self.help_.to_dict()

        finished_at: str | Unset = UNSET
        if not isinstance(self.finished_at, Unset):
            finished_at = self.finished_at.isoformat()

        existing = self.existing

        trace: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.trace, Unset):
            trace = []
            for trace_item_data in self.trace:
                trace_item = trace_item_data.to_dict()
                trace.append(trace_item)

        files: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.files, Unset):
            files = []
            for files_item_data in self.files:
                files_item = files_item_data.to_dict()
                files.append(files_item)

        files_left_out = self.files_left_out

        files_error = self.files_error

        files_expire_at: str | Unset = UNSET
        if not isinstance(self.files_expire_at, Unset):
            files_expire_at = self.files_expire_at.isoformat()

        recipe: dict[str, Any] | Unset = UNSET
        if not isinstance(self.recipe, Unset):
            recipe = self.recipe.to_dict()

        goal_reached = self.goal_reached

        goal_problem = self.goal_problem

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "id": id,
                "sandbox_id": sandbox_id,
                "state": state,
                "goal": goal,
                "integration_id": integration_id,
                "model": model,
                "max_steps": max_steps,
                "steps": steps,
                "usage": usage,
                "created_at": created_at,
                "result_url": result_url,
            }
        )
        if view is not UNSET:
            field_dict["view"] = view
        if confirm is not UNSET:
            field_dict["confirm"] = confirm
        if start_url is not UNSET:
            field_dict["start_url"] = start_url
        if schema is not UNSET:
            field_dict["schema"] = schema
        if answer is not UNSET:
            field_dict["answer"] = answer
        if data is not UNSET:
            field_dict["data"] = data
        if error is not UNSET:
            field_dict["error"] = error
        if help_ is not UNSET:
            field_dict["help"] = help_
        if finished_at is not UNSET:
            field_dict["finished_at"] = finished_at
        if existing is not UNSET:
            field_dict["existing"] = existing
        if trace is not UNSET:
            field_dict["trace"] = trace
        if files is not UNSET:
            field_dict["files"] = files
        if files_left_out is not UNSET:
            field_dict["files_left_out"] = files_left_out
        if files_error is not UNSET:
            field_dict["files_error"] = files_error
        if files_expire_at is not UNSET:
            field_dict["files_expire_at"] = files_expire_at
        if recipe is not UNSET:
            field_dict["recipe"] = recipe
        if goal_reached is not UNSET:
            field_dict["goal_reached"] = goal_reached
        if goal_problem is not UNSET:
            field_dict["goal_problem"] = goal_problem

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.sandbox_browser_run_recipe import SandboxBrowserRunRecipe
        from ..models.sandbox_desktop_run_error import SandboxDesktopRunError
        from ..models.sandbox_desktop_run_file import SandboxDesktopRunFile
        from ..models.sandbox_desktop_run_help import SandboxDesktopRunHelp
        from ..models.sandbox_desktop_run_step import SandboxDesktopRunStep
        from ..models.sandbox_desktop_run_usage import SandboxDesktopRunUsage

        d = dict(src_dict)
        id = d.pop("id")

        sandbox_id = d.pop("sandbox_id")

        state = check_sandbox_desktop_run_state(d.pop("state"))

        goal = d.pop("goal")

        integration_id = d.pop("integration_id")

        model = d.pop("model")

        max_steps = d.pop("max_steps")

        steps = d.pop("steps")

        usage = SandboxDesktopRunUsage.from_dict(d.pop("usage"))

        created_at = datetime.datetime.fromisoformat(d.pop("created_at"))

        result_url = d.pop("result_url")

        view = d.pop("view", UNSET)

        confirm = d.pop("confirm", UNSET)

        start_url = d.pop("start_url", UNSET)

        schema = d.pop("schema", UNSET)

        answer = d.pop("answer", UNSET)

        data = d.pop("data", UNSET)

        _error = d.pop("error", UNSET)
        error: SandboxDesktopRunError | Unset
        if isinstance(_error, Unset):
            error = UNSET
        else:
            error = SandboxDesktopRunError.from_dict(_error)

        _help_ = d.pop("help", UNSET)
        help_: SandboxDesktopRunHelp | Unset
        if isinstance(_help_, Unset):
            help_ = UNSET
        else:
            help_ = SandboxDesktopRunHelp.from_dict(_help_)

        _finished_at = d.pop("finished_at", UNSET)
        finished_at: datetime.datetime | Unset
        if isinstance(_finished_at, Unset):
            finished_at = UNSET
        else:
            finished_at = datetime.datetime.fromisoformat(_finished_at)

        existing = d.pop("existing", UNSET)

        _trace = d.pop("trace", UNSET)
        trace: list[SandboxDesktopRunStep] | Unset = UNSET
        if _trace is not UNSET:
            trace = []
            for trace_item_data in _trace:
                trace_item = SandboxDesktopRunStep.from_dict(trace_item_data)

                trace.append(trace_item)

        _files = d.pop("files", UNSET)
        files: list[SandboxDesktopRunFile] | Unset = UNSET
        if _files is not UNSET:
            files = []
            for files_item_data in _files:
                files_item = SandboxDesktopRunFile.from_dict(files_item_data)

                files.append(files_item)

        files_left_out = d.pop("files_left_out", UNSET)

        files_error = d.pop("files_error", UNSET)

        _files_expire_at = d.pop("files_expire_at", UNSET)
        files_expire_at: datetime.datetime | Unset
        if isinstance(_files_expire_at, Unset):
            files_expire_at = UNSET
        else:
            files_expire_at = datetime.datetime.fromisoformat(_files_expire_at)

        _recipe = d.pop("recipe", UNSET)
        recipe: SandboxBrowserRunRecipe | Unset
        if isinstance(_recipe, Unset):
            recipe = UNSET
        else:
            recipe = SandboxBrowserRunRecipe.from_dict(_recipe)

        goal_reached = d.pop("goal_reached", UNSET)

        goal_problem = d.pop("goal_problem", UNSET)

        sandbox_desktop_run = cls(
            id=id,
            sandbox_id=sandbox_id,
            state=state,
            goal=goal,
            integration_id=integration_id,
            model=model,
            max_steps=max_steps,
            steps=steps,
            usage=usage,
            created_at=created_at,
            result_url=result_url,
            view=view,
            confirm=confirm,
            start_url=start_url,
            schema=schema,
            answer=answer,
            data=data,
            error=error,
            help_=help_,
            finished_at=finished_at,
            existing=existing,
            trace=trace,
            files=files,
            files_left_out=files_left_out,
            files_error=files_error,
            files_expire_at=files_expire_at,
            recipe=recipe,
            goal_reached=goal_reached,
            goal_problem=goal_problem,
        )

        sandbox_desktop_run.additional_properties = d
        return sandbox_desktop_run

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
