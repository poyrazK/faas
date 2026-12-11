from typing import Literal

AppWebhookDataChangeRuleOpsItem = Literal["delete", "insert", "update"]

APP_WEBHOOK_DATA_CHANGE_RULE_OPS_ITEM_VALUES: set[AppWebhookDataChangeRuleOpsItem] = {
    "delete",
    "insert",
    "update",
}


def check_app_webhook_data_change_rule_ops_item(value: str) -> AppWebhookDataChangeRuleOpsItem:
    if value in APP_WEBHOOK_DATA_CHANGE_RULE_OPS_ITEM_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {APP_WEBHOOK_DATA_CHANGE_RULE_OPS_ITEM_VALUES!r}")
