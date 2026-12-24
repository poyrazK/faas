from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.start_project_release_environment import (
    StartProjectReleaseEnvironment,
)
from ...models.start_project_release_request import StartProjectReleaseRequest
from ...models.start_project_release_response import StartProjectReleaseResponse
from ...types import Response


def _get_kwargs(
    slug: str,
    environment: StartProjectReleaseEnvironment,
    *,
    body: StartProjectReleaseRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/projects/{slug}/environments/{environment}/release-sets/start".format(
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | StartProjectReleaseResponse | None:
    if response.status_code == 201:
        response_201 = StartProjectReleaseResponse.from_dict(response.json())

        return response_201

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | StartProjectReleaseResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    environment: StartProjectReleaseEnvironment,
    *,
    client: AuthenticatedClient | Client,
    body: StartProjectReleaseRequest,
) -> Response[Problem | StartProjectReleaseResponse]:
    """Publish a project's first production release set (preview).

     Copies each app's running deployment, variables and secrets to a production release without a build,
    waits until every public web app's copy answers, then moves production to all copies in one step. A
    failure before that step leaves production as it was. The request waits for the copies, up to two
    minutes. Replacing production values also needs the secrets:write and env:write scopes.

    Args:
        slug (str):
        environment (StartProjectReleaseEnvironment):
        body (StartProjectReleaseRequest): Confirms a release start plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | StartProjectReleaseResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    environment: StartProjectReleaseEnvironment,
    *,
    client: AuthenticatedClient | Client,
    body: StartProjectReleaseRequest,
) -> Problem | StartProjectReleaseResponse | None:
    """Publish a project's first production release set (preview).

     Copies each app's running deployment, variables and secrets to a production release without a build,
    waits until every public web app's copy answers, then moves production to all copies in one step. A
    failure before that step leaves production as it was. The request waits for the copies, up to two
    minutes. Replacing production values also needs the secrets:write and env:write scopes.

    Args:
        slug (str):
        environment (StartProjectReleaseEnvironment):
        body (StartProjectReleaseRequest): Confirms a release start plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | StartProjectReleaseResponse
    """

    return sync_detailed(
        slug=slug,
        environment=environment,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    environment: StartProjectReleaseEnvironment,
    *,
    client: AuthenticatedClient | Client,
    body: StartProjectReleaseRequest,
) -> Response[Problem | StartProjectReleaseResponse]:
    """Publish a project's first production release set (preview).

     Copies each app's running deployment, variables and secrets to a production release without a build,
    waits until every public web app's copy answers, then moves production to all copies in one step. A
    failure before that step leaves production as it was. The request waits for the copies, up to two
    minutes. Replacing production values also needs the secrets:write and env:write scopes.

    Args:
        slug (str):
        environment (StartProjectReleaseEnvironment):
        body (StartProjectReleaseRequest): Confirms a release start plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | StartProjectReleaseResponse]
    """

    kwargs = _get_kwargs(
        slug=slug,
        environment=environment,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    environment: StartProjectReleaseEnvironment,
    *,
    client: AuthenticatedClient | Client,
    body: StartProjectReleaseRequest,
) -> Problem | StartProjectReleaseResponse | None:
    """Publish a project's first production release set (preview).

     Copies each app's running deployment, variables and secrets to a production release without a build,
    waits until every public web app's copy answers, then moves production to all copies in one step. A
    failure before that step leaves production as it was. The request waits for the copies, up to two
    minutes. Replacing production values also needs the secrets:write and env:write scopes.

    Args:
        slug (str):
        environment (StartProjectReleaseEnvironment):
        body (StartProjectReleaseRequest): Confirms a release start plan.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | StartProjectReleaseResponse
    """

    return (
        await asyncio_detailed(
            slug=slug,
            environment=environment,
            client=client,
            body=body,
        )
    ).parsed
