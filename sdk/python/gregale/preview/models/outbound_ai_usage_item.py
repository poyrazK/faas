from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Any, TypeVar

from attrs import define as _attrs_define
from attrs import field as _attrs_field

from ..types import UNSET, Unset

if TYPE_CHECKING:
    from ..models.outbound_ai_usage_estimate import OutboundAIUsageEstimate


T = TypeVar("T", bound="OutboundAIUsageItem")


@_attrs_define
class OutboundAIUsageItem:
    """One UTC-day rollup for a caller and model. input_tokens includes cached reads and cache writes, which are also
    reported separately.

    """

    caller: str
    """App UUID, "runs" for stateless Runs, or "replay" for replayed calls."""
    model: str
    """Provider-reported model; "other" collects models beyond the daily distinct-model cap and "unknown" covers
    responses without one."""
    requests: int
    error_requests: int
    usage_unknown_requests: int
    """Calls whose usage the provider did not report, such as an answer cut before its end. Those in estimates
    count at an estimate; the rest count zero tokens and cost."""
    input_tokens: int
    cached_input_tokens: int
    cache_write_tokens: int
    output_tokens: int
    images: int
    """Images billed per image."""
    audio_seconds: int
    """Seconds of transcribed audio."""
    characters: int
    """Characters of speech input."""
    video_seconds: int
    """Seconds of generated video."""
    web_searches: int
    """Web searches as the provider bills them: per call, query or grounded prompt."""
    file_searches: int
    """File search calls."""
    code_session_gb: int
    """GB of code-interpreter container sessions."""
    cached_requests: int
    """Requests the response cache served, with no tokens or cost."""
    cache_saved_millicents: int
    """Provider cost the response cache avoided, priced from the cached responses at the current price list."""
    prompt_cache_saved_millicents: int
    """What provider prompt caching saved against plain input prices; negative when cache writes outweighed reads."""
    input_audio_tokens: int
    """Audio part of input_tokens, priced at the audio input price."""
    output_audio_tokens: int
    """Audio part of output_tokens, priced at the audio output price."""
    truncated_requests: int
    """Answered calls that stopped at the output-token limit."""
    refused_requests: int
    """Answered calls the provider refused or filtered."""
    empty_requests: int
    """Answered calls with no text and no requested tools."""
    invalid_json_requests: int
    """Answered calls whose requested JSON, or tool-call arguments, did not parse."""
    tool_error_requests: int
    """Calls whose newest turn reported a failed tool."""
    good_feedback: int
    """Calls rated good."""
    bad_feedback: int
    """Calls rated bad."""
    evaluated_requests: int
    """Calls an online evaluation scored."""
    evaluation_score_sum: int
    """Sum of their scores from 1 to 5; divide by evaluated_requests for the mean."""
    evaluation_errors: int
    """Sampled calls the judge could not score."""
    cost_millicents: int | Unset = UNSET
    """Priced from the list in effect at each call, else the built-in catalog, and rounded up per call; zero for an
    unpriced model."""
    free_requests: int | Unset = UNSET
    """Calls the provider does not charge for, such as counting tokens or a moderation check. Left out when zero."""
    estimates: list[OutboundAIUsageEstimate] | Unset = UNSET
    """The part of usage_unknown_requests counted at an estimate, by reason. Its cost is already in
    cost_millicents. Left out when nothing was estimated."""
    additional_properties: dict[str, Any] = _attrs_field(init=False, factory=dict)

    def to_dict(self) -> dict[str, Any]:
        caller = self.caller

        model = self.model

        requests = self.requests

        error_requests = self.error_requests

        usage_unknown_requests = self.usage_unknown_requests

        input_tokens = self.input_tokens

        cached_input_tokens = self.cached_input_tokens

        cache_write_tokens = self.cache_write_tokens

        output_tokens = self.output_tokens

        images = self.images

        audio_seconds = self.audio_seconds

        characters = self.characters

        video_seconds = self.video_seconds

        web_searches = self.web_searches

        file_searches = self.file_searches

        code_session_gb = self.code_session_gb

        cached_requests = self.cached_requests

        cache_saved_millicents = self.cache_saved_millicents

        prompt_cache_saved_millicents = self.prompt_cache_saved_millicents

        input_audio_tokens = self.input_audio_tokens

        output_audio_tokens = self.output_audio_tokens

        truncated_requests = self.truncated_requests

        refused_requests = self.refused_requests

        empty_requests = self.empty_requests

        invalid_json_requests = self.invalid_json_requests

        tool_error_requests = self.tool_error_requests

        good_feedback = self.good_feedback

        bad_feedback = self.bad_feedback

        evaluated_requests = self.evaluated_requests

        evaluation_score_sum = self.evaluation_score_sum

        evaluation_errors = self.evaluation_errors

        cost_millicents = self.cost_millicents

        free_requests = self.free_requests

        estimates: list[dict[str, Any]] | Unset = UNSET
        if not isinstance(self.estimates, Unset):
            estimates = []
            for estimates_item_data in self.estimates:
                estimates_item = estimates_item_data.to_dict()
                estimates.append(estimates_item)

        field_dict: dict[str, Any] = {}
        field_dict.update(self.additional_properties)
        field_dict.update(
            {
                "caller": caller,
                "model": model,
                "requests": requests,
                "error_requests": error_requests,
                "usage_unknown_requests": usage_unknown_requests,
                "input_tokens": input_tokens,
                "cached_input_tokens": cached_input_tokens,
                "cache_write_tokens": cache_write_tokens,
                "output_tokens": output_tokens,
                "images": images,
                "audio_seconds": audio_seconds,
                "characters": characters,
                "video_seconds": video_seconds,
                "web_searches": web_searches,
                "file_searches": file_searches,
                "code_session_gb": code_session_gb,
                "cached_requests": cached_requests,
                "cache_saved_millicents": cache_saved_millicents,
                "prompt_cache_saved_millicents": prompt_cache_saved_millicents,
                "input_audio_tokens": input_audio_tokens,
                "output_audio_tokens": output_audio_tokens,
                "truncated_requests": truncated_requests,
                "refused_requests": refused_requests,
                "empty_requests": empty_requests,
                "invalid_json_requests": invalid_json_requests,
                "tool_error_requests": tool_error_requests,
                "good_feedback": good_feedback,
                "bad_feedback": bad_feedback,
                "evaluated_requests": evaluated_requests,
                "evaluation_score_sum": evaluation_score_sum,
                "evaluation_errors": evaluation_errors,
            }
        )
        if cost_millicents is not UNSET:
            field_dict["cost_millicents"] = cost_millicents
        if free_requests is not UNSET:
            field_dict["free_requests"] = free_requests
        if estimates is not UNSET:
            field_dict["estimates"] = estimates

        return field_dict

    @classmethod
    def from_dict(cls: type[T], src_dict: Mapping[str, Any]) -> T:
        from ..models.outbound_ai_usage_estimate import OutboundAIUsageEstimate

        d = dict(src_dict)
        caller = d.pop("caller")

        model = d.pop("model")

        requests = d.pop("requests")

        error_requests = d.pop("error_requests")

        usage_unknown_requests = d.pop("usage_unknown_requests")

        input_tokens = d.pop("input_tokens")

        cached_input_tokens = d.pop("cached_input_tokens")

        cache_write_tokens = d.pop("cache_write_tokens")

        output_tokens = d.pop("output_tokens")

        images = d.pop("images")

        audio_seconds = d.pop("audio_seconds")

        characters = d.pop("characters")

        video_seconds = d.pop("video_seconds")

        web_searches = d.pop("web_searches")

        file_searches = d.pop("file_searches")

        code_session_gb = d.pop("code_session_gb")

        cached_requests = d.pop("cached_requests")

        cache_saved_millicents = d.pop("cache_saved_millicents")

        prompt_cache_saved_millicents = d.pop("prompt_cache_saved_millicents")

        input_audio_tokens = d.pop("input_audio_tokens")

        output_audio_tokens = d.pop("output_audio_tokens")

        truncated_requests = d.pop("truncated_requests")

        refused_requests = d.pop("refused_requests")

        empty_requests = d.pop("empty_requests")

        invalid_json_requests = d.pop("invalid_json_requests")

        tool_error_requests = d.pop("tool_error_requests")

        good_feedback = d.pop("good_feedback")

        bad_feedback = d.pop("bad_feedback")

        evaluated_requests = d.pop("evaluated_requests")

        evaluation_score_sum = d.pop("evaluation_score_sum")

        evaluation_errors = d.pop("evaluation_errors")

        cost_millicents = d.pop("cost_millicents", UNSET)

        free_requests = d.pop("free_requests", UNSET)

        _estimates = d.pop("estimates", UNSET)
        estimates: list[OutboundAIUsageEstimate] | Unset = UNSET
        if _estimates is not UNSET:
            estimates = []
            for estimates_item_data in _estimates:
                estimates_item = OutboundAIUsageEstimate.from_dict(estimates_item_data)

                estimates.append(estimates_item)

        outbound_ai_usage_item = cls(
            caller=caller,
            model=model,
            requests=requests,
            error_requests=error_requests,
            usage_unknown_requests=usage_unknown_requests,
            input_tokens=input_tokens,
            cached_input_tokens=cached_input_tokens,
            cache_write_tokens=cache_write_tokens,
            output_tokens=output_tokens,
            images=images,
            audio_seconds=audio_seconds,
            characters=characters,
            video_seconds=video_seconds,
            web_searches=web_searches,
            file_searches=file_searches,
            code_session_gb=code_session_gb,
            cached_requests=cached_requests,
            cache_saved_millicents=cache_saved_millicents,
            prompt_cache_saved_millicents=prompt_cache_saved_millicents,
            input_audio_tokens=input_audio_tokens,
            output_audio_tokens=output_audio_tokens,
            truncated_requests=truncated_requests,
            refused_requests=refused_requests,
            empty_requests=empty_requests,
            invalid_json_requests=invalid_json_requests,
            tool_error_requests=tool_error_requests,
            good_feedback=good_feedback,
            bad_feedback=bad_feedback,
            evaluated_requests=evaluated_requests,
            evaluation_score_sum=evaluation_score_sum,
            evaluation_errors=evaluation_errors,
            cost_millicents=cost_millicents,
            free_requests=free_requests,
            estimates=estimates,
        )

        outbound_ai_usage_item.additional_properties = d
        return outbound_ai_usage_item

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
