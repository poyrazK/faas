from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.ai_development_issue import AIDevelopmentIssue
from ...models.ai_development_secret import AIDevelopmentSecret
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: AIDevelopmentIssue,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/apps/{slug}/ai-development/tokens".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> AIDevelopmentSecret | Problem | None:
    if response.status_code == 201:
        response_201 = AIDevelopmentSecret.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[AIDevelopmentSecret | Problem]:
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
    body: AIDevelopmentIssue,
) -> Response[AIDevelopmentSecret | Problem]:
    """Issue an expiring credential and return its secret once.

     Issue an expiring credential and return its secret once. Requires MFA and deploy-write scope.

    Args:
        slug (str):
        body (AIDevelopmentIssue): Request to issue a scoped AI development credential.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AIDevelopmentSecret | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: AIDevelopmentIssue,
) -> AIDevelopmentSecret | Problem | None:
    """Issue an expiring credential and return its secret once.

     Issue an expiring credential and return its secret once. Requires MFA and deploy-write scope.

    Args:
        slug (str):
        body (AIDevelopmentIssue): Request to issue a scoped AI development credential.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AIDevelopmentSecret | Problem
    """

    return sync_detailed(
        slug=slug,
        client=client,
        body=body,
    ).parsed


async def asyncio_detailed(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: AIDevelopmentIssue,
) -> Response[AIDevelopmentSecret | Problem]:
    """Issue an expiring credential and return its secret once.

     Issue an expiring credential and return its secret once. Requires MFA and deploy-write scope.

    Args:
        slug (str):
        body (AIDevelopmentIssue): Request to issue a scoped AI development credential.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AIDevelopmentSecret | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        body=body,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    *,
    client: AuthenticatedClient | Client,
    body: AIDevelopmentIssue,
) -> AIDevelopmentSecret | Problem | None:
    """Issue an expiring credential and return its secret once.

     Issue an expiring credential and return its secret once. Requires MFA and deploy-write scope.

    Args:
        slug (str):
        body (AIDevelopmentIssue): Request to issue a scoped AI development credential.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AIDevelopmentSecret | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
