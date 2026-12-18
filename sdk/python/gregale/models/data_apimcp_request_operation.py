from typing import Literal

DataAPIMCPRequestOperation = Literal[
    "delete", "indexes", "insert", "rpc", "schema", "select", "sign_file", "update", "write_rpc"
]

DATA_APIMCP_REQUEST_OPERATION_VALUES: set[DataAPIMCPRequestOperation] = {
    "delete",
    "indexes",
    "insert",
    "rpc",
    "schema",
    "select",
    "sign_file",
    "update",
    "write_rpc",
}


def check_data_apimcp_request_operation(value: str) -> DataAPIMCPRequestOperation:
    if value in DATA_APIMCP_REQUEST_OPERATION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATA_APIMCP_REQUEST_OPERATION_VALUES!r}")
