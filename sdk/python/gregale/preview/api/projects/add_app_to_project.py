from http import HTTPStatus
from typing import Any
from urllib.parse import quote

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.add_project_app_request import AddProjectAppRequest
from ...models.app_response import AppResponse
from ...models.problem import Problem
from ...types import Response


def _get_kwargs(
    slug: str,
    *,
    body: AddProjectAppRequest,
) -> dict[str, Any]:
    headers: dict[str, Any] = {}

    _kwargs: dict[str, Any] = {
        "method": "post",
        "url": "/v1/projects/{slug}/apps".format(
            slug=quote(str(slug), safe=""),
        ),
    }

    _kwargs["json"] = body.to_dict()

    headers["Content-Type"] = "application/json"

    _kwargs["headers"] = headers
    return _kwargs


def _parse_response(*, client: AuthenticatedClient | Client, response: httpx.Response) -> AppResponse | Problem | None:
    if response.status_code == 200:
        response_200 = AppResponse.from_dict(response.json())

        return response_200

    if response.status_code == 400:
        response_400 = Problem.from_dict(response.json())

        return response_400

    if response.status_code == 401:
        response_401 = Problem.from_dict(response.json())

        return response_401

    if response.status_code == 404:
        response_404 = Problem.from_dict(response.json())

        return response_404

    if response.status_code == 409:
        response_409 = Problem.from_dict(response.json())

        return response_409

    if response.status_code == 422:
        response_422 = Problem.from_dict(response.json())

        return response_422

    if response.status_code == 429:
        response_429 = Problem.from_dict(response.json())

        return response_429

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[AppResponse | Problem]:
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
    body: AddProjectAppRequest,
) -> Response[AppResponse | Problem]:
    """Move a standalone app into a project.

     The app keeps its slug, URL, domains, secrets and deployments, and its
    production deployment becomes the project's production lane, so the
    project's full environment clones copy it. The move is refused with
    409 when the app is already in a project
    (project_app_already_in_project), has deployments outside production
    (project_app_has_scoped_deployments), its name is taken in the project
    (project_workload_name_taken), or the app and the project have
    different owners (project_app_owner_mismatch). Previews, sandboxes,
    developer copies and functions are refused with 422
    (project_app_not_movable). In a project that is linked to a
    repository or has published a release, the app keeps serving its own
    deployment until a production release includes it; an installation
    that does not allow this yet refuses the move with 409
    (project_app_managed). A move cannot be undone yet. With
    stop_scopes the app's non-production scopes stop serving in the same
    step instead of refusing the move; their settings stay.

    Args:
        slug (str):
        body (AddProjectAppRequest): Names the standalone app to move into the project.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AppResponse | Problem]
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
    body: AddProjectAppRequest,
) -> AppResponse | Problem | None:
    """Move a standalone app into a project.

     The app keeps its slug, URL, domains, secrets and deployments, and its
    production deployment becomes the project's production lane, so the
    project's full environment clones copy it. The move is refused with
    409 when the app is already in a project
    (project_app_already_in_project), has deployments outside production
    (project_app_has_scoped_deployments), its name is taken in the project
    (project_workload_name_taken), or the app and the project have
    different owners (project_app_owner_mismatch). Previews, sandboxes,
    developer copies and functions are refused with 422
    (project_app_not_movable). In a project that is linked to a
    repository or has published a release, the app keeps serving its own
    deployment until a production release includes it; an installation
    that does not allow this yet refuses the move with 409
    (project_app_managed). A move cannot be undone yet. With
    stop_scopes the app's non-production scopes stop serving in the same
    step instead of refusing the move; their settings stay.

    Args:
        slug (str):
        body (AddProjectAppRequest): Names the standalone app to move into the project.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AppResponse | Problem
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
    body: AddProjectAppRequest,
) -> Response[AppResponse | Problem]:
    """Move a standalone app into a project.

     The app keeps its slug, URL, domains, secrets and deployments, and its
    production deployment becomes the project's production lane, so the
    project's full environment clones copy it. The move is refused with
    409 when the app is already in a project
    (project_app_already_in_project), has deployments outside production
    (project_app_has_scoped_deployments), its name is taken in the project
    (project_workload_name_taken), or the app and the project have
    different owners (project_app_owner_mismatch). Previews, sandboxes,
    developer copies and functions are refused with 422
    (project_app_not_movable). In a project that is linked to a
    repository or has published a release, the app keeps serving its own
    deployment until a production release includes it; an installation
    that does not allow this yet refuses the move with 409
    (project_app_managed). A move cannot be undone yet. With
    stop_scopes the app's non-production scopes stop serving in the same
    step instead of refusing the move; their settings stay.

    Args:
        slug (str):
        body (AddProjectAppRequest): Names the standalone app to move into the project.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[AppResponse | Problem]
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
    body: AddProjectAppRequest,
) -> AppResponse | Problem | None:
    """Move a standalone app into a project.

     The app keeps its slug, URL, domains, secrets and deployments, and its
    production deployment becomes the project's production lane, so the
    project's full environment clones copy it. The move is refused with
    409 when the app is already in a project
    (project_app_already_in_project), has deployments outside production
    (project_app_has_scoped_deployments), its name is taken in the project
    (project_workload_name_taken), or the app and the project have
    different owners (project_app_owner_mismatch). Previews, sandboxes,
    developer copies and functions are refused with 422
    (project_app_not_movable). In a project that is linked to a
    repository or has published a release, the app keeps serving its own
    deployment until a production release includes it; an installation
    that does not allow this yet refuses the move with 409
    (project_app_managed). A move cannot be undone yet. With
    stop_scopes the app's non-production scopes stop serving in the same
    step instead of refusing the move; their settings stay.

    Args:
        slug (str):
        body (AddProjectAppRequest): Names the standalone app to move into the project.

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        AppResponse | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            client=client,
            body=body,
        )
    ).parsed
