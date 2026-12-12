# Expire delivered media

Treat ordinary WhatsApp uploads as a bounded local cache after confirmed Telegram
delivery. Reuse the existing mapped Telegram file and provider history fallback
for new requests. Do not change the bytes available to pending or reviewed work.
