document.addEventListener('DOMContentLoaded', async () => {
  const video = document.querySelector('#webrtc-video')
  const peer = new RTCPeerConnection()
  const request = new AbortController()
  window.addEventListener('pagehide', () => {
    request.abort()
    peer.close()
  }, { once: true })
  const media = new MediaStream()
  video.srcObject = media
  peer.ontrack = event => media.addTrack(event.track)
  peer.addTransceiver('video', { direction: 'recvonly' })
  peer.addTransceiver('audio', { direction: 'recvonly' })
  try {
    await peer.setLocalDescription(await peer.createOffer())
    // Signaling sends one offer, with no later trickle ICE messages.
    await waitForCandidates(peer, request.signal)
    if (request.signal.aborted) return
    const response = await fetch(document.querySelector('#webrtc-url').value, {
      method: 'POST',
      signal: request.signal,
      body: new URLSearchParams({ data: btoa(peer.localDescription.sdp) })
    })
    if (!response.ok) throw new Error('Signalling failed: HTTP ' + response.status)
    await peer.setRemoteDescription({ type: 'answer', sdp: atob(await response.text()) })
  } catch (error) {
    peer.close()
    if (!request.signal.aborted) console.error(error)
  }
})

function waitForCandidates (peer, signal) {
  if (signal.aborted || peer.iceGatheringState === 'complete') return
  return new Promise(resolve => {
    const timer = setTimeout(finish, 2500)
    function finish () {
      clearTimeout(timer)
      peer.removeEventListener('icegatheringstatechange', check)
      signal.removeEventListener('abort', finish)
      resolve()
    }
    function check () {
      if (peer.iceGatheringState === 'complete') finish()
    }
    peer.addEventListener('icegatheringstatechange', check)
    signal.addEventListener('abort', finish)
  })
}
