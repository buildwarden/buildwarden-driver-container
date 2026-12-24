# The relay's image: the relay's released binary and nothing else. The driver
# makes it on the user's machine when no relay_image is named, from the binary
# relaysource.Get put in the context, and tags it by content hash.
FROM scratch
COPY --chmod=0555 relay-binary /relay
USER 65532:65532
ENTRYPOINT ["/relay"]
