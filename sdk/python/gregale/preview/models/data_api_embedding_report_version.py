from typing import Literal

DataAPIEmbeddingReportVersion = Literal[1]

DATA_API_EMBEDDING_REPORT_VERSION_VALUES: set[DataAPIEmbeddingReportVersion] = {
    1,
}


def check_data_api_embedding_report_version(value: int) -> DataAPIEmbeddingReportVersion:
    if value in DATA_API_EMBEDDING_REPORT_VERSION_VALUES:
        return value
    raise TypeError(f"Unexpected value {value!r}. Expected one of {DATA_API_EMBEDDING_REPORT_VERSION_VALUES!r}")
