"""OpenAPI documentation shared by the public routes: bearer token and error responses.

Only documentation: the token is checked by app.core.security and the errors are raised by
app.core.errors, whose body is {"error": {"code", "message"}, "correlationId"} (SAD 3.3).
"""

from fastapi import FastAPI
from fastapi.security import HTTPBearer
from pydantic import BaseModel

# Declares the token in the contract. auto_error=False: get_current_user does the checking.
BEARER = HTTPBearer(
    auto_error=False,
    scheme_name="bearerAuth",
    bearerFormat="JWT",
    description="RS256 access token issued by the Auth service, with the marketing_user role.",
)


class ErrorDetail(BaseModel):
    code: str
    message: str


class ErrorResponse(BaseModel):
    error: ErrorDetail
    correlationId: str | None


_RETRY_AFTER = {"Retry-After": {"description": "Seconds to wait.", "schema": {"type": "integer"}}}

# status: (code, default description, example message)
_ERRORS: dict[int, tuple[str, str, str]] = {
    400: ("VALIDATION_ERROR", "Invalid request.", "Invalid fields: body.name"),
    401: ("INVALID_TOKEN", "Missing, invalid or expired token.", "Invalid or missing token."),
    403: ("INSUFFICIENT_ROLE", "The token has no marketing_user role.", "Insufficient role."),
    404: (
        "RESOURCE_NOT_FOUND",
        "Not found, or it belongs to another company.",
        "Campaign not found.",
    ),
    409: ("CONFLICT", "The campaign or job is not in the right state.", "Conflict."),
    413: ("FILE_TOO_LARGE", "The brief is larger than 20 MB.", "File exceeds the 20 MB limit."),
    415: (
        "UNSUPPORTED_FILE_TYPE",
        "Not a pdf, docx, pptx, txt or md file, or its content does not match the extension.",
        "Allowed file types: pdf, docx, pptx, txt, md.",
    ),
    429: ("RATE_LIMIT_EXCEEDED", "Too many requests.", "Try again later."),
    503: (
        "SERVICE_UNAVAILABLE",
        "A service this route depends on is unavailable.",
        "Message broker unavailable.",
    ),
}


def errors(*statuses: int, **descriptions: str) -> dict[int | str, dict]:
    """The error responses of a public route: 401, 403 and the given statuses.

    A keyword `e409="..."` replaces the default description of that status.
    """
    responses: dict[int | str, dict] = {}
    for status in sorted({401, 403, *statuses}):
        code, description, message = _ERRORS[status]
        example = {"error": {"code": code, "message": message}, "correlationId": "c0ffee00"}
        responses[status] = {
            "model": ErrorResponse,
            "description": f"{code}: {descriptions.get(f'e{status}', description)}",
            "content": {"application/json": {"example": example}},
        }
        if status in (429, 503):
            responses[status]["headers"] = _RETRY_AFTER
    return responses


def without_422(app: FastAPI) -> None:
    """Drop FastAPI's automatic 422 from the contract: invalid requests get a 400 (errors.py)."""
    build = app.openapi

    def openapi() -> dict:
        if app.openapi_schema is None:
            schema = build()
            for operations in schema["paths"].values():
                for operation in operations.values():
                    operation.get("responses", {}).pop("422", None)
            for name in ("HTTPValidationError", "ValidationError"):
                schema.get("components", {}).get("schemas", {}).pop(name, None)
        return app.openapi_schema

    app.openapi = openapi
