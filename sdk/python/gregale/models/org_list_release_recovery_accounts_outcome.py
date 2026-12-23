from typing import Literal

OrgListReleaseRecoveryAccountsOutcome = Literal["recovered", "remaining"]

ORG_LIST_RELEASE_RECOVERY_ACCOUNTS_OUTCOME_VALUES: set[OrgListReleaseRecoveryAccountsOutcome] = {
    "recovered",
    "remaining",
}


def check_org_list_release_recovery_accounts_outcome(value: str) -> OrgListReleaseRecoveryAccountsOutcome:
    if value in ORG_LIST_RELEASE_RECOVERY_ACCOUNTS_OUTCOME_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {ORG_LIST_RELEASE_RECOVERY_ACCOUNTS_OUTCOME_VALUES!r}"
    )
