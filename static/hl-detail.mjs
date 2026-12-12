import * as THREE from './vendor/three.module.min.mjs';
import { WORLD_W, parseDemBinary, stationTerrain } from './hl-terrain.mjs?v=2';

// Geometry is built at the maximum exaggeration once. A shared transform keeps
// contours and the surface together without recalculating vertices on drag.
export function reliefScale(value) {
  return Math.max(1, Math.min(11, Number(value))) / 11;
}

export function makeDetail(buffer, latitude, texture) {
  const dem = parseDemBinary(buffer);
  const terrain = stationTerrain(dem, latitude);
  const group = new THREE.Group();
  const geometry = new THREE.PlaneGeometry(WORLD_W, terrain.depth, dem.cols - 1, dem.rows - 1);
  terrain.heightGrid.forEach((height, i) => geometry.attributes.position.setZ(i, height));
  geometry.setAttribute('color', new THREE.BufferAttribute(terrain.colorArray, 3));
  geometry.computeVertexNormals();
  const relief = new THREE.MeshStandardMaterial({ vertexColors: true });
  const photo = new THREE.MeshStandardMaterial({ map: texture });
  const mesh = new THREE.Mesh(geometry, relief);
  mesh.rotation.x = -Math.PI / 2;
  group.add(mesh);
  const contours = new THREE.Group();
  group.add(contours);
  for (const coords of [terrain.minorCoords, terrain.midCoords, terrain.majorCoords]) {
    const geo = new THREE.BufferGeometry();
    geo.setAttribute('position', new THREE.BufferAttribute(coords, 3));
    contours.add(new THREE.LineSegments(geo, new THREE.LineBasicMaterial({ transparent: true, depthWrite: false })));
  }
  const pin = new THREE.Mesh(new THREE.SphereGeometry(0.14, 12, 8), new THREE.MeshBasicMaterial({ color: 0xd4372c }));
  pin.position.y = 0.12;
  group.add(pin);
  return {
    group, contours, pin,
    elevation: dem.grid[Math.floor(dem.grid.length / 2)],
    theme(cloud) {
      mesh.material = cloud && texture ? photo : relief;
      contours.children.forEach((line, i) => {
        line.material.color.setHex(mesh.material === photo ? 0xfff5de : 0x775f42);
        line.material.opacity = [0.12, 0.22, 0.36][i];
      });
    },
    dispose() {
      geometry.dispose();
      photo.dispose();
      relief.dispose();
      texture?.dispose();
      for (const item of [pin, ...contours.children]) {
        item.geometry.dispose();
        item.material.dispose();
      }
    },
  };
}
