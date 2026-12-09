"""Data shapes of the API: request and response bodies."""

from typing import Annotated

from pydantic import BaseModel, Field, StringConstraints, field_validator

# Something@something.something, without spaces (simple check, no extra library)
EMAIL_PATTERN = r"^[^@\s]+@[^@\s]+\.[^@\s]+$"

Email = Annotated[
    str,
    StringConstraints(strip_whitespace=True, to_lower=True, max_length=254, pattern=EMAIL_PATTERN),
]
Name = Annotated[str, StringConstraints(strip_whitespace=True, min_length=1, max_length=100)]


class RegisterRequest(BaseModel):
    """Body of POST /api/v1/auth/register (architecture document, Table 7)."""

    email: Email
    password: Annotated[str, Field(min_length=12, max_length=64)]
    companyName: Name
    fullName: Name

    @field_validator("password")
    @classmethod
    def password_fits_in_bcrypt(cls, password: str) -> str:
        # bcrypt only accepts up to 72 bytes (accents and emojis use more than 1 byte)
        if len(password.encode("utf-8")) > 72:
            raise ValueError("Password is too long.")
        return password


class RegisterResponse(BaseModel):
    """The new account. It never contains the password or its hash."""

    userId: str
    companyId: str
    email: str
    fullName: str
    role: str




class LoginRequest(BaseModel):
    """Body of POST /api/v1/auth/login (architecture document, Table 7)."""

    email: Email
    password: Annotated[str, Field(min_length=1, max_length=64)]

    @field_validator("password")
    @classmethod
    def password_fits_in_bcrypt(cls, password: str) -> str:
        if len(password.encode("utf-8")) > 72:
            raise ValueError("Password is too long.")
        return password


class LoginResponse(BaseModel):
    """The access token the frontend sends as 'Authorization: Bearer <accessToken>'."""

    accessToken: str
    tokenType: str = "Bearer"
    expiresIn: int  # seconds


class PublicKeyResponse(BaseModel):
    """The public key the other services use to check the tokens."""

    kid: str
    algorithm: str
    publicKeyPem: str




class BrandProfileResponse(BaseModel):
    """One version of the brand profile of a company (FR3)."""

    companyId: str
    version: str
    name: str
    logoFileId: str | None
    colours: list[str]
    mission: str
    vision: str
    background: str
    website: str
    audience: str
    tone: str
    updatedAt: str




Colour = Annotated[str, StringConstraints(strip_whitespace=True, to_upper=True, pattern=r"^#[0-9A-Fa-f]{6}$")]
LongText = Annotated[str, StringConstraints(strip_whitespace=True, max_length=2000)]
ShortText = Annotated[str, StringConstraints(strip_whitespace=True, max_length=200)]
# Empty, or an http(s) address without spaces
Website = Annotated[str, StringConstraints(strip_whitespace=True, max_length=300, pattern=r"^(https?://[^\s/]+\S*)?$")]
# Format of the File Service ids: "file_" + 26 characters (a-z, 2-7)
FileId = Annotated[str, StringConstraints(pattern=r"^file_[a-z2-7]{26}$")]


class BrandProfileUpdate(BaseModel):
    """Body of PUT /api/v1/company/profile (architecture document, Table 7). Replaces the whole profile."""

    name: Name
    logoFileId: FileId | None = None
    colours: Annotated[list[Colour], Field(max_length=10)] = []
    mission: LongText = ""
    vision: LongText = ""
    background: LongText = ""
    website: Website = ""
    audience: LongText = ""
    tone: ShortText = ""




class InternalBrandProfileResponse(BrandProfileResponse):
    """A brand profile version for other services. current = false when a newer version exists."""

    current: bool