// Run from the same origin as the server. Pass a muted <video autoplay playsinline>.
// const close = await watchWHEP(video, '/stream/cam/channel/0/whep');
// await close();
async function watchWHEP(video, endpoint, token) {
  const pc = new RTCPeerConnection({bundlePolicy: 'max-bundle'});
  const headers = token ? {Authorization: 'Bearer ' + token} : {};
  let resource;
  const close = async () => {
    pc.close();
    video.srcObject = null;
    if (resource) await fetch(resource, {method: 'DELETE', headers, keepalive: true});
  };
  try {
    const media = new MediaStream();
    video.srcObject = media;
    pc.ontrack = ({track}) => media.addTrack(track);
    pc.addTransceiver('video', {direction: 'recvonly'});
    await pc.setLocalDescription(await pc.createOffer());
    if (pc.iceGatheringState !== 'complete') {
      await new Promise(resolve => pc.onicegatheringstatechange = () => {
        if (pc.iceGatheringState === 'complete') resolve();
      });
    }
    const response = await fetch(endpoint, {method: 'POST', body: pc.localDescription.sdp,
      headers: {...headers, 'Content-Type': 'application/sdp'}});
    if (response.status !== 201 || !response.headers.get('Location')) throw new Error('WHEP negotiation failed');
    resource = new URL(response.headers.get('Location'), response.url);
    if (resource.origin !== location.origin) {
      resource = null;
      throw new Error('Unexpected session origin');
    }
    await pc.setRemoteDescription({type: 'answer', sdp: await response.text()});
    return close;
  } catch (error) {
    await close();
    throw error;
  }
}
