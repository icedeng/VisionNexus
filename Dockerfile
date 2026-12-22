FROM node:22-alpine AS admin-ui-builder

WORKDIR /src/admin-ui
RUN corepack enable
COPY admin-ui/package.json admin-ui/pnpm-lock.yaml admin-ui/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY admin-ui/ ./
COPY docs/open-platform/ /src/docs/open-platform/
COPY examples/open-platform/ /src/examples/open-platform/
RUN pnpm build

FROM alpine:latest

ARG TARGETARCH

ENV TZ=Asia/Shanghai

RUN apk --no-cache add ca-certificates \
	ffmpeg \
	tzdata

WORKDIR /app

ADD ./build/linux_${TARGETARCH}/visionnexus ./
COPY --from=admin-ui-builder /src/admin-ui/dist /app/www

COPY LICENSE NOTICE.md THIRD_PARTY_NOTICES.md ./
COPY third_party/licenses/*.txt ./third_party/licenses/
ARG VERSION=v1.0.0
LABEL Name=visionnexus Version="${VERSION}" \
      org.opencontainers.image.version="${VERSION}"

EXPOSE 15123

CMD [ "./visionnexus" ]
