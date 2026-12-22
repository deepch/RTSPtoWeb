document.addEventListener('DOMContentLoaded', async () => {
  const video = document.querySelector('#webrtc-video')
  const peer = new RTCPeerConnection()
  window.addEventListener('pagehide', () => peer.close(), { once: true })
  const media = new MediaStream()
  video.srcObject = media
  peer.ontrack = event => media.addTrack(event.track)
  peer.addTransceiver('video', { direction: 'recvonly' })
  peer.addTransceiver('audio', { direction: 'recvonly' })
  try {
    await peer.setLocalDescription(await peer.createOffer())
    const response = await fetch(document.querySelector('#webrtc-url').value, {
      method: 'POST',
      body: new URLSearchParams({ data: btoa(peer.localDescription.sdp) })
    })
    if (!response.ok) throw new Error('Signalling failed: HTTP ' + response.status)
    await peer.setRemoteDescription({ type: 'answer', sdp: atob(await response.text()) })
  } catch (error) {
    peer.close()
    console.error(error)
  }
})
