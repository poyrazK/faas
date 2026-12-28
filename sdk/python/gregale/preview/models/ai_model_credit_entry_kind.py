from typing import Literal

AIModelCreditEntryKind = Literal["grant", "purchase", "refund"]

AI_MODEL_CREDIT_ENTRY_KIND_VALUES: set[AIModelCreditEntryKind] = {
    "grant",
    "purchase",
    "refund",
}


def check_ai_model_credit_entry_kind(value: str) -> AIModelCreditEntryKind:
    if value in AI_MODEL_CREDIT_ENTRY_KIND_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {AI_MODEL_CREDIT_ENTRY_KIND_VALUES!r}")
