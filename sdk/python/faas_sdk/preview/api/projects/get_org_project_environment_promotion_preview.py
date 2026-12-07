from http import HTTPStatus
from typing import Any
from urllib.parse import quote
from uuid import UUID

import httpx

from ... import errors
from ...client import AuthenticatedClient, Client
from ...models.problem import Problem
from ...models.project_environment_promotion_preview_response import ProjectEnvironmentPromotionPreviewResponse
from ...types import UNSET, Response, Unset


def _get_kwargs(
    organization: str,
    slug: str,
    environment: str,
    *,
    from_: str,
    sync_config: bool | Unset = False,
    backup_max_age: str | Unset = UNSET,
    postgres_schema_baselines: str | Unset = UNSET,
    postgres_writer_evidence: str | Unset = UNSET,
    postgres_writer_selection: str | Unset = UNSET,
    postgres_writer_qualification: UUID | Unset = UNSET,
) -> dict[str, Any]:

    params: dict[str, Any] = {}

    params["from"] = from_

    params["sync_config"] = sync_config

    params["backup_max_age"] = backup_max_age

    params["postgres_schema_baselines"] = postgres_schema_baselines

    params["postgres_writer_evidence"] = postgres_writer_evidence

    params["postgres_writer_selection"] = postgres_writer_selection

    json_postgres_writer_qualification: str | Unset = UNSET
    if not isinstance(postgres_writer_qualification, Unset):
        json_postgres_writer_qualification = str(postgres_writer_qualification)
    params["postgres_writer_qualification"] = json_postgres_writer_qualification

    params = {k: v for k, v in params.items() if v is not UNSET and v is not None}

    _kwargs: dict[str, Any] = {
        "method": "get",
        "url": "/v1/orgs/{organization}/projects/{slug}/environments/{environment}/promotion-preview".format(
            organization=quote(str(organization), safe=""),
            slug=quote(str(slug), safe=""),
            environment=quote(str(environment), safe=""),
        ),
        "params": params,
    }

    return _kwargs


def _parse_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Problem | ProjectEnvironmentPromotionPreviewResponse | None:
    if response.status_code == 200:
        response_200 = ProjectEnvironmentPromotionPreviewResponse.from_dict(response.json())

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

    if client.raise_on_unexpected_status:
        raise errors.UnexpectedStatus(response.status_code, response.content)
    else:
        return None


def _build_response(
    *, client: AuthenticatedClient | Client, response: httpx.Response
) -> Response[Problem | ProjectEnvironmentPromotionPreviewResponse]:
    return Response(
        status_code=HTTPStatus(response.status_code),
        content=response.content,
        headers=response.headers,
        parsed=_parse_response(client=client, response=response),
    )


def sync_detailed(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    from_: str,
    sync_config: bool | Unset = False,
    backup_max_age: str | Unset = UNSET,
    postgres_schema_baselines: str | Unset = UNSET,
    postgres_writer_evidence: str | Unset = UNSET,
    postgres_writer_selection: str | Unset = UNSET,
    postgres_writer_qualification: UUID | Unset = UNSET,
) -> Response[Problem | ProjectEnvironmentPromotionPreviewResponse]:
    """Preview promotion between organization project environments.

     Builds a company promotion plan from current source and target state. Protected target environments
    require an owner or admin to approve the exact returned plan.

    Args:
        organization (str):
        slug (str):
        environment (str):
        from_ (str):
        sync_config (bool | Unset):  Default: False.
        backup_max_age (str | Unset):
        postgres_schema_baselines (str | Unset):
        postgres_writer_evidence (str | Unset):
        postgres_writer_selection (str | Unset):
        postgres_writer_qualification (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentPromotionPreviewResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        from_=from_,
        sync_config=sync_config,
        backup_max_age=backup_max_age,
        postgres_schema_baselines=postgres_schema_baselines,
        postgres_writer_evidence=postgres_writer_evidence,
        postgres_writer_selection=postgres_writer_selection,
        postgres_writer_qualification=postgres_writer_qualification,
    )

    response = client.get_httpx_client().request(
        **kwargs,
    )

    return _build_response(client=client, response=response)


def sync(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    from_: str,
    sync_config: bool | Unset = False,
    backup_max_age: str | Unset = UNSET,
    postgres_schema_baselines: str | Unset = UNSET,
    postgres_writer_evidence: str | Unset = UNSET,
    postgres_writer_selection: str | Unset = UNSET,
    postgres_writer_qualification: UUID | Unset = UNSET,
) -> Problem | ProjectEnvironmentPromotionPreviewResponse | None:
    """Preview promotion between organization project environments.

     Builds a company promotion plan from current source and target state. Protected target environments
    require an owner or admin to approve the exact returned plan.

    Args:
        organization (str):
        slug (str):
        environment (str):
        from_ (str):
        sync_config (bool | Unset):  Default: False.
        backup_max_age (str | Unset):
        postgres_schema_baselines (str | Unset):
        postgres_writer_evidence (str | Unset):
        postgres_writer_selection (str | Unset):
        postgres_writer_qualification (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentPromotionPreviewResponse
    """

    return sync_detailed(
        organization=organization,
        slug=slug,
        environment=environment,
        client=client,
        from_=from_,
        sync_config=sync_config,
        backup_max_age=backup_max_age,
        postgres_schema_baselines=postgres_schema_baselines,
        postgres_writer_evidence=postgres_writer_evidence,
        postgres_writer_selection=postgres_writer_selection,
        postgres_writer_qualification=postgres_writer_qualification,
    ).parsed


async def asyncio_detailed(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    from_: str,
    sync_config: bool | Unset = False,
    backup_max_age: str | Unset = UNSET,
    postgres_schema_baselines: str | Unset = UNSET,
    postgres_writer_evidence: str | Unset = UNSET,
    postgres_writer_selection: str | Unset = UNSET,
    postgres_writer_qualification: UUID | Unset = UNSET,
) -> Response[Problem | ProjectEnvironmentPromotionPreviewResponse]:
    """Preview promotion between organization project environments.

     Builds a company promotion plan from current source and target state. Protected target environments
    require an owner or admin to approve the exact returned plan.

    Args:
        organization (str):
        slug (str):
        environment (str):
        from_ (str):
        sync_config (bool | Unset):  Default: False.
        backup_max_age (str | Unset):
        postgres_schema_baselines (str | Unset):
        postgres_writer_evidence (str | Unset):
        postgres_writer_selection (str | Unset):
        postgres_writer_qualification (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Response[Problem | ProjectEnvironmentPromotionPreviewResponse]
    """

    kwargs = _get_kwargs(
        organization=organization,
        slug=slug,
        environment=environment,
        from_=from_,
        sync_config=sync_config,
        backup_max_age=backup_max_age,
        postgres_schema_baselines=postgres_schema_baselines,
        postgres_writer_evidence=postgres_writer_evidence,
        postgres_writer_selection=postgres_writer_selection,
        postgres_writer_qualification=postgres_writer_qualification,
    )

    response = await client.get_async_httpx_client().request(**kwargs)

    return _build_response(client=client, response=response)


async def asyncio(
    organization: str,
    slug: str,
    environment: str,
    *,
    client: AuthenticatedClient | Client,
    from_: str,
    sync_config: bool | Unset = False,
    backup_max_age: str | Unset = UNSET,
    postgres_schema_baselines: str | Unset = UNSET,
    postgres_writer_evidence: str | Unset = UNSET,
    postgres_writer_selection: str | Unset = UNSET,
    postgres_writer_qualification: UUID | Unset = UNSET,
) -> Problem | ProjectEnvironmentPromotionPreviewResponse | None:
    """Preview promotion between organization project environments.

     Builds a company promotion plan from current source and target state. Protected target environments
    require an owner or admin to approve the exact returned plan.

    Args:
        organization (str):
        slug (str):
        environment (str):
        from_ (str):
        sync_config (bool | Unset):  Default: False.
        backup_max_age (str | Unset):
        postgres_schema_baselines (str | Unset):
        postgres_writer_evidence (str | Unset):
        postgres_writer_selection (str | Unset):
        postgres_writer_qualification (UUID | Unset):

    Raises:
        errors.UnexpectedStatus: If the server returns an undocumented status code and Client.raise_on_unexpected_status is True.
        httpx.TimeoutException: If the request takes longer than Client.timeout.

    Returns:
        Problem | ProjectEnvironmentPromotionPreviewResponse
    """

    return (
        await asyncio_detailed(
            organization=organization,
            slug=slug,
            environment=environment,
            client=client,
            from_=from_,
            sync_config=sync_config,
            backup_max_age=backup_max_age,
            postgres_schema_baselines=postgres_schema_baselines,
            postgres_writer_evidence=postgres_writer_evidence,
            postgres_writer_selection=postgres_writer_selection,
            postgres_writer_qualification=postgres_writer_qualification,
        )
    ).parsed
