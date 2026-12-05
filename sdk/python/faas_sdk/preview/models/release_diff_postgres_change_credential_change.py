from typing import Literal

ReleaseDiffPostgresChangeCredentialChange = Literal["replaced", "rotated"]

RELEASE_DIFF_POSTGRES_CHANGE_CREDENTIAL_CHANGE_VALUES: set[ReleaseDiffPostgresChangeCredentialChange] = {
    "replaced",
    "rotated",
}


def check_release_diff_postgres_change_credential_change(value: str) -> ReleaseDiffPostgresChangeCredentialChange:
    if value in RELEASE_DIFF_POSTGRES_CHANGE_CREDENTIAL_CHANGE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {RELEASE_DIFF_POSTGRES_CHANGE_CREDENTIAL_CHANGE_VALUES!r}"
    )
