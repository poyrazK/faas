from typing import Literal

PostgresPromotionTimelineBindingGroupKind = Literal["binding", "unattributed"]

POSTGRES_PROMOTION_TIMELINE_BINDING_GROUP_KIND_VALUES: set[PostgresPromotionTimelineBindingGroupKind] = {
    "binding",
    "unattributed",
}


def check_postgres_promotion_timeline_binding_group_kind(value: str) -> PostgresPromotionTimelineBindingGroupKind:
    if value in POSTGRES_PROMOTION_TIMELINE_BINDING_GROUP_KIND_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {POSTGRES_PROMOTION_TIMELINE_BINDING_GROUP_KIND_VALUES!r}"
    )
