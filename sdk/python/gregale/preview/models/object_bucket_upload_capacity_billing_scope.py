from typing import Literal

ObjectBucketUploadCapacityBillingScope = Literal["account", "organization"]

OBJECT_BUCKET_UPLOAD_CAPACITY_BILLING_SCOPE_VALUES: set[ObjectBucketUploadCapacityBillingScope] = {
    "account",
    "organization",
}


def check_object_bucket_upload_capacity_billing_scope(value: str) -> ObjectBucketUploadCapacityBillingScope:
    if value in OBJECT_BUCKET_UPLOAD_CAPACITY_BILLING_SCOPE_VALUES:
        return value
    raise TypeError(
        f"Unexpected value {value!r}. Expected one of {OBJECT_BUCKET_UPLOAD_CAPACITY_BILLING_SCOPE_VALUES!r}"
    )
