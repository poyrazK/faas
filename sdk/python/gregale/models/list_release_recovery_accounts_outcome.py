from typing import Literal

ListReleaseRecoveryAccountsOutcome = Literal["recovered", "remaining"]

LIST_RELEASE_RECOVERY_ACCOUNTS_OUTCOME_VALUES: set[ListReleaseRecoveryAccountsOutcome] = {
    "recovered",
    "remaining",
}


def check_list_release_recovery_accounts_outcome(value: str) -> ListReleaseRecoveryAccountsOutcome:
    if value in LIST_RELEASE_RECOVERY_ACCOUNTS_OUTCOME_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {LIST_RELEASE_RECOVERY_ACCOUNTS_OUTCOME_VALUES!r}")
