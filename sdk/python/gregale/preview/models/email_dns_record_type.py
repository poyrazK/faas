from typing import Literal

EmailDNSRecordType = Literal["CNAME", "MX", "TXT"]

EMAIL_DNS_RECORD_TYPE_VALUES: set[EmailDNSRecordType] = {
    "CNAME",
    "MX",
    "TXT",
}


def check_email_dns_record_type(value: str) -> EmailDNSRecordType:
    if value in EMAIL_DNS_RECORD_TYPE_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {EMAIL_DNS_RECORD_TYPE_VALUES!r}")
