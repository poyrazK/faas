from typing import Literal

ReleaseNotesSummaryState = Literal["failed", "ready", "writing"]

RELEASE_NOTES_SUMMARY_STATE_VALUES: set[ReleaseNotesSummaryState] = {
    "failed",
    "ready",
    "writing",
}


def check_release_notes_summary_state(value: str) -> ReleaseNotesSummaryState:
    if value in RELEASE_NOTES_SUMMARY_STATE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {RELEASE_NOTES_SUMMARY_STATE_VALUES!r}")
