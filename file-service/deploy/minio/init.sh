#!/bin/sh
# One-shot setup of MinIO for the File Service (D13, D14), run by the minio-init
# container (mc client) once MinIO is healthy. Idempotent: safe on every start.
#
#   1. bucket brightfield-files
#   2. default bucket encryption SSE-S3 (objects written without the header are
#      encrypted too)
#   3. user file-service with a policy limited to s3:GetObject, s3:PutObject,
#      s3:DeleteObject, s3:AbortMultipartUpload and s3:ListBucket on that bucket
#      (abort: a failed upload over 16 MiB must not leave its parts behind)
#
# Secrets come from the environment and are never printed. Do not add `set -x`.
set -eu

: "${MINIO_URL:?MINIO_URL is required (e.g. http://minio:9000)}"
: "${MINIO_ROOT_USER:?MINIO_ROOT_USER is required}"
: "${MINIO_ROOT_PASSWORD:?MINIO_ROOT_PASSWORD is required}"
: "${FS_MINIO_ACCESS_KEY:?FS_MINIO_ACCESS_KEY is required}"
: "${FS_MINIO_SECRET_KEY:?FS_MINIO_SECRET_KEY is required}"
bucket=${FS_MINIO_BUCKET:-brightfield-files}
policy=file-service-rw

# mc reads the alias from MC_HOST_<alias>: the root password is not on a
# command line. The generated credentials are hex, so they need no URL escaping.
scheme=${MINIO_URL%%://*}
hostport=${MINIO_URL#*://}
export MC_HOST_local="$scheme://$MINIO_ROOT_USER:$MINIO_ROOT_PASSWORD@$hostport"

mc ready local

mc mb --ignore-existing "local/$bucket"
mc encrypt set sse-s3 "local/$bucket"
mc encrypt info "local/$bucket"

policy_file=$(mktemp)
trap 'rm -f "$policy_file"' EXIT
cat >"$policy_file" <<EOF
{
  "Version": "2012-10-17",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": ["s3:ListBucket"],
      "Resource": ["arn:aws:s3:::$bucket"]
    },
    {
      "Effect": "Allow",
      "Action": ["s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload"],
      "Resource": ["arn:aws:s3:::$bucket/*"]
    }
  ]
}
EOF
mc admin policy create local "$policy" "$policy_file"

# Creates the user, or resets its secret key to the current value.
mc admin user add local "$FS_MINIO_ACCESS_KEY" "$FS_MINIO_SECRET_KEY" >/dev/null
echo "user $FS_MINIO_ACCESS_KEY is set"

# Attaching an already attached policy is an error for mc: check first. The mc
# image has no grep, hence the case.
user_info=$(mc admin user info local "$FS_MINIO_ACCESS_KEY" --json)
case $user_info in
*"\"$policy\""*) echo "policy $policy already attached to $FS_MINIO_ACCESS_KEY" ;;
*) mc admin policy attach local "$policy" --user "$FS_MINIO_ACCESS_KEY" ;;
esac

# Dev only: a second bucket, to check in the integration tests that the
# file-service user cannot touch any other bucket. Not set in production.
if [ -n "${FS_DEV_OTHER_BUCKET:-}" ]; then
	mc mb --ignore-existing "local/$FS_DEV_OTHER_BUCKET"
fi

echo "minio-init done"
