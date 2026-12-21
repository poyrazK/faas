from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.git_hub_push_release import GitHubPushRelease
from ...models.problem import Problem
from ...types import UNSET, Response, Unset


def _get_kwargs(
    slug: str,
    commit_sha: str,
    *,
    deployment_id: UUID | Unset = UNSET,
    branch: str | Unset = UNSET,
    run_id: str | Unset = UNSET,
    run_attempt: str | Unset = UNSET,
    deploy_run_id: str | Unset = UNSET,
    deploy_run_attempt: str | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    json_deployment_id: str | Unset = UNSET
    if not isinstance(deployment_id, Unset):
        json_deployment_id = str(deployment_id)
    params["deployment_id"] = json_deployment_id

    params["branch"] = branch

    params["run_id"] = run_id

    params["run_attempt"] = run_attempt

    params["deploy_run_id"] = deploy_run_id

    params["deploy_run_attempt"] = deploy_run_attempt

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/apps/{slug}/github/pushes/{commit_sha}".format(
            slug=quote(str(slug), safe=""),
            commit_sha=quote(str(commit_sha), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> GitHubPushRelease | Problem | None:
    if response.status_code == 200:
        response_200 = GitHubPushRelease.from_dict(response.json())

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

    if response.status_code == 503:
        response_503 = Problem.from_dict(response.json())

        return response_503

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[GitHubPushRelease | Problem]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    slug: str,
    commit_sha: str,
    *,
    client: AuthenticatedClient,
    deployment_id: UUID | Unset = UNSET,
    branch: str | Unset = UNSET,
    run_id: str | Unset = UNSET,
    run_attempt: str | Unset = UNSET,
    deploy_run_id: str | Unset = UNSET,
    deploy_run_attempt: str | Unset = UNSET,
) -> Response[GitHubPushRelease | Problem]:
    """Read the exact production release triggered by a GitHub push.

     Follow a branch push through its exact deployment and build. A
    successful HTTP check is the platform's recorded response for that
    deployment. When one deployment owns 100% of production traffic, the
    result identifies it separately. For a direct push handled by the default Gregale GitHub
    Actions workflow, read the workflow attempt and any release it produced.
    With a configured CI gate, read the upstream CI attempt and its downstream
    deploy workflow. Repeat with the branch, deployment ID and exact CI and
    deploy attempts when available. This is a read-only operation.

    Args:
        slug (str):
        commit_sha (str):
        deployment_id (UUID | Unset):
        branch (str | Unset):
        run_id (str | Unset):
        run_attempt (str | Unset):
        deploy_run_id (str | Unset):
        deploy_run_attempt (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[GitHubPushRelease | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        commit_sha=commit_sha,
        deployment_id=deployment_id,
        branch=branch,
        run_id=run_id,
        run_attempt=run_attempt,
        deploy_run_id=deploy_run_id,
        deploy_run_attempt=deploy_run_attempt,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    slug: str,
    commit_sha: str,
    *,
    client: AuthenticatedClient,
    deployment_id: UUID | Unset = UNSET,
    branch: str | Unset = UNSET,
    run_id: str | Unset = UNSET,
    run_attempt: str | Unset = UNSET,
    deploy_run_id: str | Unset = UNSET,
    deploy_run_attempt: str | Unset = UNSET,
) -> GitHubPushRelease | Problem | None:
    """Read the exact production release triggered by a GitHub push.

     Follow a branch push through its exact deployment and build. A
    successful HTTP check is the platform's recorded response for that
    deployment. When one deployment owns 100% of production traffic, the
    result identifies it separately. For a direct push handled by the default Gregale GitHub
    Actions workflow, read the workflow attempt and any release it produced.
    With a configured CI gate, read the upstream CI attempt and its downstream
    deploy workflow. Repeat with the branch, deployment ID and exact CI and
    deploy attempts when available. This is a read-only operation.

    Args:
        slug (str):
        commit_sha (str):
        deployment_id (UUID | Unset):
        branch (str | Unset):
        run_id (str | Unset):
        run_attempt (str | Unset):
        deploy_run_id (str | Unset):
        deploy_run_attempt (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        GitHubPushRelease | Problem
    """

    return sync_detailed(
        slug=slug,
        commit_sha=commit_sha,
        client=client,
        deployment_id=deployment_id,
        branch=branch,
        run_id=run_id,
        run_attempt=run_attempt,
        deploy_run_id=deploy_run_id,
        deploy_run_attempt=deploy_run_attempt,
    ).parsed


async def asyncio_detailed(
    slug: str,
    commit_sha: str,
    *,
    client: AuthenticatedClient,
    deployment_id: UUID | Unset = UNSET,
    branch: str | Unset = UNSET,
    run_id: str | Unset = UNSET,
    run_attempt: str | Unset = UNSET,
    deploy_run_id: str | Unset = UNSET,
    deploy_run_attempt: str | Unset = UNSET,
) -> Response[GitHubPushRelease | Problem]:
    """Read the exact production release triggered by a GitHub push.

     Follow a branch push through its exact deployment and build. A
    successful HTTP check is the platform's recorded response for that
    deployment. When one deployment owns 100% of production traffic, the
    result identifies it separately. For a direct push handled by the default Gregale GitHub
    Actions workflow, read the workflow attempt and any release it produced.
    With a configured CI gate, read the upstream CI attempt and its downstream
    deploy workflow. Repeat with the branch, deployment ID and exact CI and
    deploy attempts when available. This is a read-only operation.

    Args:
        slug (str):
        commit_sha (str):
        deployment_id (UUID | Unset):
        branch (str | Unset):
        run_id (str | Unset):
        run_attempt (str | Unset):
        deploy_run_id (str | Unset):
        deploy_run_attempt (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[GitHubPushRelease | Problem]
    """

    kwargs = _get_kwargs(
        slug=slug,
        commit_sha=commit_sha,
        deployment_id=deployment_id,
        branch=branch,
        run_id=run_id,
        run_attempt=run_attempt,
        deploy_run_id=deploy_run_id,
        deploy_run_attempt=deploy_run_attempt,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    slug: str,
    commit_sha: str,
    *,
    client: AuthenticatedClient,
    deployment_id: UUID | Unset = UNSET,
    branch: str | Unset = UNSET,
    run_id: str | Unset = UNSET,
    run_attempt: str | Unset = UNSET,
    deploy_run_id: str | Unset = UNSET,
    deploy_run_attempt: str | Unset = UNSET,
) -> GitHubPushRelease | Problem | None:
    """Read the exact production release triggered by a GitHub push.

     Follow a branch push through its exact deployment and build. A
    successful HTTP check is the platform's recorded response for that
    deployment. When one deployment owns 100% of production traffic, the
    result identifies it separately. For a direct push handled by the default Gregale GitHub
    Actions workflow, read the workflow attempt and any release it produced.
    With a configured CI gate, read the upstream CI attempt and its downstream
    deploy workflow. Repeat with the branch, deployment ID and exact CI and
    deploy attempts when available. This is a read-only operation.

    Args:
        slug (str):
        commit_sha (str):
        deployment_id (UUID | Unset):
        branch (str | Unset):
        run_id (str | Unset):
        run_attempt (str | Unset):
        deploy_run_id (str | Unset):
        deploy_run_attempt (str | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        GitHubPushRelease | Problem
    """

    return (
        await asyncio_detailed(
            slug=slug,
            commit_sha=commit_sha,
            client=client,
            deployment_id=deployment_id,
            branch=branch,
            run_id=run_id,
            run_attempt=run_attempt,
            deploy_run_id=deploy_run_id,
            deploy_run_attempt=deploy_run_attempt,
        )
    ).parsed
