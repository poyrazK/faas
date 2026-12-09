from http import HTTPStatus
from typing import Any, cast
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.production_replay_draft_plan import ProductionReplayDraftPlan
from ...types import Response


def _get_kwargs(
    slug: str,
    comparison: UUID,
    *,
    body: ProductionReplayDraftPlan,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "put",
        "url": "/v1/apps/{slug}/replay-comparisons/{comparison}/draft".format(
            slug=quote(str(slug), safe=""),
            comparison=quote(str(comparison), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Any | Problem | None:
    if response.status_code == 204:
        response_204 = cast(Any, None)
        return response_204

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


def _build_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> Response[Any | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ProductionReplayDraftPlan,
) -> Response[Any | Problem]:
    """Save the approved comparison repair plan before creating its GitHub draft.

     An identical plan may be submitted again. The plan pins the reviewed base, fix commit, tested Git
    tree, and fixture digest.

    Args:
        slug (str):
        comparison (UUID):
        body (ProductionReplayDraftPlan): The reviewed source and target for publishing a replay
            repair as a draft.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        comparison=comparison,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ProductionReplayDraftPlan,
) -> Any | Problem | None:
    """Save the approved comparison repair plan before creating its GitHub draft.

     An identical plan may be submitted again. The plan pins the reviewed base, fix commit, tested Git
    tree, and fixture digest.

    Args:
        slug (str):
        comparison (UUID):
        body (ProductionReplayDraftPlan): The reviewed source and target for publishing a replay
            repair as a draft.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return sync_detailed(
        slug=slug,
        comparison=comparison,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ProductionReplayDraftPlan,
) -> Response[Any | Problem]:
    """Save the approved comparison repair plan before creating its GitHub draft.

     An identical plan may be submitted again. The plan pins the reviewed base, fix commit, tested Git
    tree, and fixture digest.

    Args:
        slug (str):
        comparison (UUID):
        body (ProductionReplayDraftPlan): The reviewed source and target for publishing a replay
            repair as a draft.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Any | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        comparison=comparison,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    comparison: UUID,
    *,
    client: AuthenticatedClient | Client,
    body: ProductionReplayDraftPlan,
) -> Any | Problem | None:
    """Save the approved comparison repair plan before creating its GitHub draft.

     An identical plan may be submitted again. The plan pins the reviewed base, fix commit, tested Git
    tree, and fixture digest.

    Args:
        slug (str):
        comparison (UUID):
        body (ProductionReplayDraftPlan): The reviewed source and target for publishing a replay
            repair as a draft.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Any | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            comparison=comparison,
            client=client,
            body=body,
        )
    ).parsed
