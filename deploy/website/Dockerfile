# The context is a staging directory, not the website sources or standalone image.
FROM scratch
COPY ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY website /website
COPY site /site
USER 65532:65532
EXPOSE 30255
ENTRYPOINT ["/website", ":30255", "/site"]
