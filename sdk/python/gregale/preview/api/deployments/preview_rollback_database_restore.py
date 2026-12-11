from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.rollback_database_restore_preview import RollbackDatabaseRestorePreview
from ...types import UNSET, Response


def _get_kwargs(
    slug: str,
    *,
    expected_current_deployment_id: str,
    target_deployment_id: str,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["expected_current_deployment_id"] = expected_current_deployment_id

    params["target_deployment_id"] = target_deployment_id

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/database-switches/rollback-preview".format(
            slug=quote(str(slug), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | RollbackDatabaseRestorePreview | None:
    if response.status_code == 200:
        response_200 = RollbackDatabaseRestorePreview.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 403:
        response_403 = Problem.from_dict(response.json())

        return response_403

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | RollbackDatabaseRestorePreview]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    expected_current_deployment_id: str,
    target_deployment_id: str,
) -> Response[Problem | RollbackDatabaseRestorePreview]:
    """Preview a managed database restore for an exact rollback pair.

     Read-only check of the database, restore point, and release tasks the copy would roll back past.
    Starting the rollback rechecks conditions.

    Args:
        slug (str):
        expected_current_deployment_id (str):
        target_deployment_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RollbackDatabaseRestorePreview]
    """

    kwargs = _get_kwargs(
        slug=slug,
        expected_current_deployment_id=expected_current_deployment_id,
        target_deployment_id=target_deployment_id,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    expected_current_deployment_id: str,
    target_deployment_id: str,
) -> Problem | RollbackDatabaseRestorePreview | None:
    """Preview a managed database restore for an exact rollback pair.

     Read-only check of the database, restore point, and release tasks the copy would roll back past.
    Starting the rollback rechecks conditions.

    Args:
        slug (str):
        expected_current_deployment_id (str):
        target_deployment_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RollbackDatabaseRestorePreview
    """

    return sync_detailed(
        slug=slug,
        client=client,
        expected_current_deployment_id=expected_current_deployment_id,
        target_deployment_id=target_deployment_id,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    expected_current_deployment_id: str,
    target_deployment_id: str,
) -> Response[Problem | RollbackDatabaseRestorePreview]:
    """Preview a managed database restore for an exact rollback pair.

     Read-only check of the database, restore point, and release tasks the copy would roll back past.
    Starting the rollback rechecks conditions.

    Args:
        slug (str):
        expected_current_deployment_id (str):
        target_deployment_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | RollbackDatabaseRestorePreview]
    """

    kwargs = _get_kwargs(
        slug=slug,
        expected_current_deployment_id=expected_current_deployment_id,
        target_deployment_id=target_deployment_id,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    expected_current_deployment_id: str,
    target_deployment_id: str,
) -> Problem | RollbackDatabaseRestorePreview | None:
    """Preview a managed database restore for an exact rollback pair.

     Read-only check of the database, restore point, and release tasks the copy would roll back past.
    Starting the rollback rechecks conditions.

    Args:
        slug (str):
        expected_current_deployment_id (str):
        target_deployment_id (str):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | RollbackDatabaseRestorePreview
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            expected_current_deployment_id=expected_current_deployment_id,
            target_deployment_id=target_deployment_id,
        )
    ).parsed
