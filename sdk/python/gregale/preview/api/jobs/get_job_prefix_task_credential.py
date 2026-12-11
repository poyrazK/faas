from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.job_prefix_task_credential_response import JobPrefixTaskCredentialResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    run: UUID,
    index: int,
) -> dict[str, Any]:

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/runtime/job-runs/{run}/tasks/{index}/object-credentials".format(
            run=quote(str(run), safe=""),
            index=quote(str(index), safe=""),
        ),
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> JobPrefixTaskCredentialResponse | Problem | None:
    if response.status_code == 200:
        response_200 = JobPrefixTaskCredentialResponse.from_dict(response.json())

        return response_200

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[JobPrefixTaskCredentialResponse | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    run: UUID,
    index: int,
    *,
    client: AuthenticatedClient,
) -> Response[JobPrefixTaskCredentialResponse | Problem]:
    """Issue a prefix run task's S3 credential.

     An AWS container credentials document for a credential that reads the run's prefix and writes only
    its output prefix, and resolves only while this attempt holds its lease (preview job-object-prefix-
    runs, ADR-20261211103408). AWS SDKs call it through AWS_CONTAINER_CREDENTIALS_FULL_URI; it answers
    no-store.

    Args:
        run (UUID):
        index (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[JobPrefixTaskCredentialResponse | Problem]
    """

    kwargs = _get_kwargs(
        run=run,
        index=index,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    run: UUID,
    index: int,
    *,
    client: AuthenticatedClient,
) -> JobPrefixTaskCredentialResponse | Problem | None:
    """Issue a prefix run task's S3 credential.

     An AWS container credentials document for a credential that reads the run's prefix and writes only
    its output prefix, and resolves only while this attempt holds its lease (preview job-object-prefix-
    runs, ADR-20261211103408). AWS SDKs call it through AWS_CONTAINER_CREDENTIALS_FULL_URI; it answers
    no-store.

    Args:
        run (UUID):
        index (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        JobPrefixTaskCredentialResponse | Problem
    """

    return sync_detailed(
        run=run,
        index=index,
        client=client,
    ).parsed


async def asyncio_detailed(
    run: UUID,
    index: int,
    *,
    client: AuthenticatedClient,
) -> Response[JobPrefixTaskCredentialResponse | Problem]:
    """Issue a prefix run task's S3 credential.

     An AWS container credentials document for a credential that reads the run's prefix and writes only
    its output prefix, and resolves only while this attempt holds its lease (preview job-object-prefix-
    runs, ADR-20261211103408). AWS SDKs call it through AWS_CONTAINER_CREDENTIALS_FULL_URI; it answers
    no-store.

    Args:
        run (UUID):
        index (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[JobPrefixTaskCredentialResponse | Problem]
    """

    kwargs = _get_kwargs(
        run=run,
        index=index,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    run: UUID,
    index: int,
    *,
    client: AuthenticatedClient,
) -> JobPrefixTaskCredentialResponse | Problem | None:
    """Issue a prefix run task's S3 credential.

     An AWS container credentials document for a credential that reads the run's prefix and writes only
    its output prefix, and resolves only while this attempt holds its lease (preview job-object-prefix-
    runs, ADR-20261211103408). AWS SDKs call it through AWS_CONTAINER_CREDENTIALS_FULL_URI; it answers
    no-store.

    Args:
        run (UUID):
        index (int):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        JobPrefixTaskCredentialResponse | Problem
    """

    return (
        await asyncio_detailed(
            run=run,
            index=index,
            client=client,
        )
    ).parsed
